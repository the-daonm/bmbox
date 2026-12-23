package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Override modes, as Redfish names them.
const (
	OverrideDisabled   = "Disabled"
	OverrideOnce       = "Once"
	OverrideContinuous = "Continuous"
)

// Override is the boot device a client asked for instead of the default
// order.
type Override struct {
	Mode   string `json:"mode"`
	Device string `json:"device"` // a Boot constant
}

// ErrPoweredOff is returned by operations that need a running node.
var ErrPoweredOff = errors.New("the node is powered off")

// Machine is the node's hardware: a QEMU process while it is powered on.
type Machine struct {
	cfg  Config
	qemu string

	mu       sync.Mutex
	proc     *process // nil when powered off
	override Override
	closed   bool
	media    Media

	inserting sync.Mutex // held while an image is downloaded and inserted
}

type process struct {
	cmd    *exec.Cmd
	qmp    *qmp
	exited chan struct{}
}

func NewMachine(c Config) (*Machine, error) {
	m := &Machine{cfg: c, qemu: "qemu-system-x86_64", override: Override{Mode: OverrideDisabled}}
	b, err := os.ReadFile(c.StateFile)
	if err == nil {
		err = json.Unmarshal(b, &m.override)
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read %s: %w", c.StateFile, err)
	}
	if c.Media != "" {
		// Left by an agent that did not stop in order.
		if err := errors.Join(removeFile(c.Media), removeFile(c.Media+".tmp")); err != nil {
			return nil, err
		}
	}
	return m, prepareStorage(c)
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Power returns PowerOn or PowerOff.
func (m *Machine) Power() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running() {
		return PowerOn
	}
	return PowerOff
}

func (m *Machine) running() bool {
	if m.proc == nil {
		return false
	}
	select {
	case <-m.proc.exited:
		return false
	default:
		return true
	}
}

// On powers the node on. A running node is left alone.
func (m *Machine) On() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.on()
}

func (m *Machine) on() error {
	if m.closed {
		return errors.New("the node is being removed")
	}
	if m.running() {
		return nil
	}
	loader, _, err := findFirmware()
	if err != nil {
		return err
	}
	var taps []*os.File
	defer func() {
		for _, f := range taps {
			f.Close() // QEMU has its own copies
		}
	}()
	for i, n := range m.cfg.NICs {
		f, err := openTap(tapName(m.cfg.Lab, m.cfg.Node, i), n.Bridge, n.MTU)
		if err != nil {
			return err
		}
		taps = append(taps, f)
	}
	_, vhostErr := os.Stat("/dev/vhost-net")
	qmpSocket := filepath.Join(os.TempDir(), "qmp-"+m.cfg.Node+".sock")
	os.Remove(qmpSocket)
	os.Remove(m.cfg.SerialSocket)

	cmd := exec.Command(m.qemu, qemuArgs(m.cfg, loader, qmpSocket, m.order(), vhostErr == nil, m.media != (Media{}))...)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.ExtraFiles = taps
	// Its own process group: a Ctrl-C meant for the agent must not reach
	// QEMU, which the agent stops itself. If the agent dies, so does the
	// container, and QEMU with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start QEMU: %w", err)
	}
	p := &process{cmd: cmd, exited: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		// The console uses the socket's presence as "powered on".
		os.Remove(m.cfg.SerialSocket)
		os.Remove(qmpSocket)
		close(p.exited)
		log.Printf("powered off (QEMU: %v)", exitText(err))
	}()
	if p.qmp, err = dialQMP(qmpSocket, p.exited); err != nil {
		_ = cmd.Process.Kill()
		<-p.exited
		return err
	}
	m.proc = p
	log.Printf("powered on, boot order %v", m.order())

	if m.override.Mode == OverrideOnce {
		// Used up by this boot. The new order applies from the next reset,
		// when QEMU hands it to the firmware again.
		if err := m.setOverride(Override{Mode: OverrideDisabled}); err != nil {
			log.Printf("warning: clear the one-time boot device: %v", err)
		}
	}
	return nil
}

func exitText(err error) string {
	if err == nil {
		return "exited"
	}
	return err.Error()
}

// Off cuts the power.
func (m *Machine) Off() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.off()
}

func (m *Machine) off() error {
	if !m.running() {
		return nil
	}
	p := m.proc
	// quit flushes the disk images; the guest sees a power cut either way.
	_, _ = p.qmp.run("quit", nil)
	select {
	case <-p.exited:
	case <-time.After(qmpTimeout):
		_ = p.cmd.Process.Kill()
		<-p.exited
	}
	m.proc = nil
	return nil
}

// Close powers the node off for good, when its container stops.
func (m *Machine) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return m.off()
}

// PowerCycle cuts the power and powers the node on again.
func (m *Machine) PowerCycle() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running() {
		return ErrPoweredOff
	}
	if err := m.off(); err != nil {
		return err
	}
	return m.on()
}

// ACPIShutdown presses the power button: the guest decides what to do.
func (m *Machine) ACPIShutdown() error { return m.command("system_powerdown") }

// restartWait is how long a graceful restart waits for the guest.
const restartWait = 5 * time.Minute

// Restart asks the guest to shut down and powers the node on once it has.
// It returns when the guest was asked; a guest that ignores it stays on.
func (m *Machine) Restart() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running() {
		return ErrPoweredOff
	}
	p := m.proc
	if _, err := p.qmp.run("system_powerdown", nil); err != nil {
		return err
	}
	go func() {
		select {
		case <-p.exited:
		case <-time.After(restartWait):
			log.Printf("graceful restart: the guest did not shut down in %s", restartWait)
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.proc != p {
			return // someone powered it on or off meanwhile
		}
		if err := m.on(); err != nil {
			log.Printf("graceful restart: %v", err)
		}
	}()
	return nil
}

// NMI sends a non-maskable interrupt.
func (m *Machine) NMI() error { return m.command("inject-nmi") }

func (m *Machine) command(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running() {
		return ErrPoweredOff
	}
	_, err := m.proc.qmp.run(name, nil)
	return err
}

// Override returns the current boot override.
func (m *Machine) Override() Override {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.override
}

// HasBootDevice reports whether the node has a device of the kind.
func (m *Machine) HasBootDevice(device string) bool {
	switch device {
	case BootNetwork:
		return len(m.cfg.NICs) > 0
	case BootDisk:
		return len(m.cfg.Disks) > 0
	case BootCD:
		return m.cfg.Media != ""
	}
	return false
}

// SetOverride changes the boot device from the next boot on.
func (m *Machine) SetOverride(o Override) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setOverride(o)
}

func (m *Machine) setOverride(o Override) error {
	if o.Mode == OverrideDisabled {
		o.Device = ""
	}
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	tmp := m.cfg.StateFile + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.cfg.StateFile); err != nil {
		return err
	}
	m.override = o
	if m.running() {
		return m.applyOrder()
	}
	return nil
}

// order is the boot order of the next boot: the override device first, then
// the default order.
func (m *Machine) order() []string {
	if m.override.Mode == OverrideDisabled || m.override.Device == "" {
		return m.cfg.Boot
	}
	out := []string{m.override.Device}
	for _, d := range m.cfg.Boot {
		if d != m.override.Device {
			out = append(out, d)
		}
	}
	return out
}

// applyOrder gives a running QEMU the boot order, for its next reset. All
// indexes are cleared first because QEMU refuses duplicates.
func (m *Machine) applyOrder() error {
	devs := bootDevices(m.cfg, m.order())
	set := func(id string, index int) error {
		_, err := m.proc.qmp.run("qom-set", map[string]any{
			"path": "/machine/peripheral/" + id, "property": "bootindex", "value": index})
		return err
	}
	for _, d := range devs {
		if err := set(d.id, -1); err != nil {
			return err
		}
	}
	for _, d := range devs {
		if d.index > 0 {
			if err := set(d.id, d.index); err != nil {
				return err
			}
		}
	}
	return nil
}
