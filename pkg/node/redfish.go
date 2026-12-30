package node

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// Redfish is the node's BMC: the part of the Redfish API that provisioning
// tools use to control power and the boot device.
type Redfish struct {
	m        *Machine
	username string
	password func() (string, error)
	sessions redfishSessions
	// skipVerify: do not check the certificate of a virtual media server.
	skipVerify atomic.Bool
}

func NewRedfish(m *Machine, b BMCConfig) *Redfish {
	return &Redfish{m: m, username: b.Username, password: passwordFrom(b.PasswordFile),
		sessions: redfishSessions{byToken: map[[sha256.Size]byte]*redfishSession{}, now: time.Now}}
}

// passwordFrom reads the BMC password when it is needed, so a changed one
// applies at once. An empty file is an error, not an empty password.
func passwordFrom(file string) func() (string, error) {
	return func() (string, error) {
		data, err := os.ReadFile(file)
		if pw := strings.TrimRight(string(data), "\r\n"); err != nil || pw != "" {
			return pw, err
		}
		return "", errors.New("the BMC password file is empty")
	}
}

type object = map[string]any

func link(path string) object { return object{"@odata.id": path} }

func collection(path, typ, name string, members ...string) object {
	links := []object{}
	for _, m := range members {
		links = append(links, link(m))
	}
	return object{"@odata.id": path, "@odata.type": "#" + typ + "." + typ, "Name": name,
		"Members": links, "Members@odata.count": len(links)}
}

const (
	root      = "/redfish/v1"
	systems   = root + "/Systems"
	managers  = root + "/Managers"
	chassis   = root + "/Chassis"
	manager   = managers + "/BMC"
	enclosure = chassis + "/Chassis"
)

func (r *Redfish) system() string { return systems + "/" + r.m.cfg.UUID }

// ServeHTTP handles the version document, service root and logins without
// authentication, as the Redfish specification asks, and the rest with it.
func (r *Redfish) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	path := strings.TrimRight(req.URL.Path, "/")
	w.Header().Set("OData-Version", "4.0")
	switch path {
	case "/redfish":
		r.get(w, req, object{"v1": root + "/"})
		return
	case root:
		r.get(w, req, r.root())
		return
	case sessions:
		if req.Method == http.MethodPost {
			r.login(w, req)
			return
		}
	}
	if !r.authorized(req) {
		w.Header().Set("WWW-Authenticate", `Basic realm="bmbox"`)
		fail(w, http.StatusUnauthorized, "authentication required")
		return
	}

	sys := r.system()
	switch path {
	case systems:
		r.get(w, req, collection(systems, "ComputerSystemCollection", "Computer System Collection", sys))
	case sys:
		switch req.Method {
		case http.MethodPatch:
			r.patchSystem(w, req)
		default:
			r.get(w, req, r.systemDoc())
		}
	case sys + "/Actions/ComputerSystem.Reset":
		r.reset(w, req)
	case sys + "/EthernetInterfaces":
		var nics []string
		for _, n := range r.m.cfg.NICs {
			nics = append(nics, path+"/"+n.MAC)
		}
		r.get(w, req, collection(path, "EthernetInterfaceCollection", "Ethernet Interface Collection", nics...))
	case sys + "/Processors":
		r.get(w, req, collection(path, "ProcessorCollection", "Processor Collection", r.processors()...))
	case sys + "/Processors/CPU0":
		r.get(w, req, processorDoc(path, r.m.cfg))
	case sys + "/SimpleStorage":
		r.get(w, req, collection(path, "SimpleStorageCollection", "Simple Storage Collection", path+"/virtio"))
	case sys + "/SimpleStorage/virtio":
		r.get(w, req, storageDoc(path, r.m.cfg))
	case sessionService:
		r.get(w, req, sessionServiceDoc())
	case sessions:
		var open []string
		for _, id := range r.sessions.ids() {
			open = append(open, sessions+"/"+id)
		}
		r.get(w, req, collection(sessions, "SessionCollection", "Session Collection", open...))
	case managers:
		r.get(w, req, collection(managers, "ManagerCollection", "Manager Collection", manager))
	case manager:
		r.get(w, req, r.managerDoc())
	case chassis:
		r.get(w, req, collection(chassis, "ChassisCollection", "Chassis Collection", enclosure))
	case enclosure:
		r.get(w, req, r.chassisDoc())
	default:
		if r.media(w, req, path) || r.gpu(w, req, path) {
			return
		}
		if id, ok := strings.CutPrefix(path, sessions+"/"); ok {
			r.session(w, req, id)
			return
		}
		if mac, ok := strings.CutPrefix(path, sys+"/EthernetInterfaces/"); ok {
			for _, n := range r.m.cfg.NICs {
				if strings.EqualFold(n.MAC, mac) {
					r.get(w, req, nicDoc(path, n))
					return
				}
			}
		}
		fail(w, http.StatusNotFound, "no such resource: "+path)
	}
}

func (r *Redfish) authorized(req *http.Request) bool {
	user, pw, ok := req.BasicAuth()
	token := req.Header.Get("X-Auth-Token")
	if !ok && token == "" {
		return false
	}
	want, err := r.password()
	if err != nil {
		log.Printf("BMC password: %v", err)
		return false
	}
	if token != "" {
		return r.sessions.valid(token, want)
	}
	return equal(user, r.username) && equal(pw, want)
}

// equal compares secrets without revealing their length or content by time.
func equal(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

func (r *Redfish) get(w http.ResponseWriter, req *http.Request, doc object) {
	if req.Method != http.MethodGet && req.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		fail(w, http.StatusMethodNotAllowed, req.Method+" is not supported on this resource")
		return
	}
	reply(w, http.StatusOK, doc)
}

func reply(w http.ResponseWriter, code int, doc object) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(doc)
}

func fail(w http.ResponseWriter, code int, msg string) {
	reply(w, code, object{"error": object{"code": "Base.1.0.GeneralError", "message": msg,
		"@Message.ExtendedInfo": []object{{"MessageId": "Base.1.0.GeneralError", "Message": msg}}}})
}

func (r *Redfish) root() object {
	return object{
		"@odata.id": root + "/", "@odata.type": "#ServiceRoot.v1_5_0.ServiceRoot",
		"Id": "RootService", "Name": "bmbox Redfish Service", "RedfishVersion": "1.6.0",
		"UUID":    r.m.cfg.UUID,
		"Systems": link(systems), "Managers": link(managers), "Chassis": link(chassis),
		"SessionService": link(sessionService),
		"Links":          object{"Sessions": link(sessions)},
	}
}

func (r *Redfish) powerState() string {
	if r.m.Power() == PowerOn {
		return "On"
	}
	return "Off"
}

// Redfish names of the boot devices.
var bootTargets = map[string]string{"Pxe": BootNetwork, "Hdd": BootDisk, "Cd": BootCD}

var resetTypes = []string{"On", "ForceOn", "ForceOff", "GracefulShutdown", "GracefulRestart",
	"ForceRestart", "PowerCycle", "PushPowerButton", "Nmi"}

func (r *Redfish) systemDoc() object {
	c, o := r.m.cfg, r.m.Override()
	target := "None"
	for name, dev := range bootTargets {
		if o.Mode != OverrideDisabled && dev == o.Device {
			target = name
		}
	}
	targets := []string{"None", "Pxe", "Hdd"}
	if r.m.HasBootDevice(BootCD) {
		targets = append(targets, "Cd")
	}
	sys := r.system()
	doc := object{
		"@odata.id": sys, "@odata.type": "#ComputerSystem.v1_10_0.ComputerSystem",
		"Id": c.UUID, "Name": c.Node, "UUID": c.UUID, "HostName": c.Node,
		"SystemType": "Virtual", "Manufacturer": "bmbox", "Model": "bmbox node",
		"SerialNumber": c.UUID,
		"Status":       object{"State": "Enabled", "Health": "OK", "HealthRollup": "OK"},
		"PowerState":   r.powerState(),
		"Boot": object{
			"BootSourceOverrideEnabled":                        o.Mode,
			"BootSourceOverrideTarget":                         target,
			"BootSourceOverrideTarget@Redfish.AllowableValues": targets,
			"BootSourceOverrideMode":                           "UEFI",
			"BootSourceOverrideMode@Redfish.AllowableValues":   []string{"UEFI"},
		},
		"ProcessorSummary":   object{"Count": 1, "CoreCount": c.CPUs, "LogicalProcessorCount": c.CPUs, "Status": object{"State": "Enabled", "Health": "OK"}},
		"MemorySummary":      object{"TotalSystemMemoryGiB": float64(c.MemoryBytes) / (1 << 30), "Status": object{"State": "Enabled", "Health": "OK"}},
		"EthernetInterfaces": link(sys + "/EthernetInterfaces"),
		"Processors":         link(sys + "/Processors"),
		"SimpleStorage":      link(sys + "/SimpleStorage"),
		"Links":              object{"ManagedBy": []object{link(manager)}, "Chassis": []object{link(enclosure)}},
		"Actions": object{"#ComputerSystem.Reset": object{
			"target":                            sys + "/Actions/ComputerSystem.Reset",
			"ResetType@Redfish.AllowableValues": resetTypes,
		}},
	}
	if len(c.GPUs) > 0 {
		doc["PCIeDevices"] = r.pcieDevices()
		doc["PCIeDevices@odata.count"] = len(c.GPUs)
	}
	return doc
}

func (r *Redfish) managerDoc() object {
	doc := object{
		"@odata.id": manager, "@odata.type": "#Manager.v1_5_0.Manager",
		"Id": "BMC", "Name": r.m.cfg.Node + " BMC", "ManagerType": "BMC", "PowerState": "On",
		"Status": object{"State": "Enabled", "Health": "OK"},
		"Links":  object{"ManagerForServers": []object{link(r.system())}, "ManagerForChassis": []object{link(enclosure)}},
	}
	if r.m.cfg.Media != "" {
		doc["VirtualMedia"] = link(virtualMedia)
	}
	return doc
}

func (r *Redfish) chassisDoc() object {
	return object{
		"@odata.id": enclosure, "@odata.type": "#Chassis.v1_5_0.Chassis",
		"Id": "Chassis", "Name": r.m.cfg.Node + " chassis", "ChassisType": "RackMount",
		"Status":     object{"State": "Enabled", "Health": "OK"},
		"PowerState": r.powerState(),
		"Links":      object{"ComputerSystems": []object{link(r.system())}, "ManagedBy": []object{link(manager)}},
	}
}

// processorDoc describes the node's CPUs as QEMU presents them: one thread
// per core. Ironic does not inspect a system without processors.
func processorDoc(path string, c Config) object {
	return object{
		"@odata.id": path, "@odata.type": "#Processor.v1_3_0.Processor",
		"Id": "CPU0", "Name": "CPU", "Socket": "CPU0", "ProcessorType": "CPU",
		"ProcessorArchitecture": "x86", "InstructionSet": "x86-64",
		"TotalCores": c.CPUs, "TotalThreads": c.CPUs,
		"Status": object{"State": "Enabled", "Health": "OK"},
	}
}

func storageDoc(path string, c Config) object {
	disks := []object{}
	for i, d := range c.Disks {
		disks = append(disks, object{"Name": serialNumber(c.Node, i), "CapacityBytes": d.Size,
			"Status": object{"State": "Enabled", "Health": "OK"}})
	}
	return object{
		"@odata.id": path, "@odata.type": "#SimpleStorage.v1_2_0.SimpleStorage",
		"Id": "virtio", "Name": "Virtio disks", "Devices": disks,
		"Status": object{"State": "Enabled", "Health": "OK"},
	}
}

func nicDoc(path string, n NIC) object {
	return object{
		"@odata.id": path, "@odata.type": "#EthernetInterface.v1_4_0.EthernetInterface",
		"Id": n.MAC, "Name": "NIC " + n.MAC, "MACAddress": n.MAC, "PermanentMACAddress": n.MAC,
		"Status": object{"State": "Enabled", "Health": "OK"},
	}
}

// decode reads a small JSON request body.
func decode(w http.ResponseWriter, req *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 64<<10)).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func (r *Redfish) patchSystem(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Boot *struct {
			Enabled *string `json:"BootSourceOverrideEnabled"`
			Target  *string `json:"BootSourceOverrideTarget"`
			Mode    *string `json:"BootSourceOverrideMode"`
		}
	}
	if !decode(w, req, &body) {
		return
	}
	if body.Boot == nil {
		fail(w, http.StatusBadRequest, "only Boot can be changed")
		return
	}
	b := body.Boot
	if b.Mode != nil && *b.Mode != "UEFI" {
		fail(w, http.StatusBadRequest, "BootSourceOverrideMode must be UEFI")
		return
	}
	o := r.m.Override()
	if b.Target != nil {
		dev, ok := bootTargets[*b.Target]
		switch {
		case *b.Target == "None":
			o = Override{Mode: OverrideDisabled}
		case !ok:
			fail(w, http.StatusBadRequest, "BootSourceOverrideTarget must be None, Pxe, Hdd or Cd")
			return
		default:
			o.Device = dev
			// A target alone is a request to use it: once, unless an
			// earlier request made overrides continuous.
			if o.Mode == OverrideDisabled {
				o.Mode = OverrideOnce
			}
		}
	}
	if b.Enabled != nil {
		switch *b.Enabled {
		case OverrideDisabled, OverrideOnce, OverrideContinuous:
			o.Mode = *b.Enabled
		default:
			fail(w, http.StatusBadRequest, "BootSourceOverrideEnabled must be Disabled, Once or Continuous")
			return
		}
	}
	if o.Device == "" {
		o.Mode = OverrideDisabled // nothing to override with
	}
	if o.Device != "" && !r.m.HasBootDevice(o.Device) {
		fail(w, http.StatusBadRequest, "the node has no such boot device")
		return
	}
	if err := r.m.SetOverride(o); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	reply(w, http.StatusOK, r.systemDoc())
}

// post refuses other methods on an action.
func post(w http.ResponseWriter, req *http.Request) bool {
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		fail(w, http.StatusMethodNotAllowed, "use POST")
		return false
	}
	return true
}

func (r *Redfish) reset(w http.ResponseWriter, req *http.Request) {
	if !post(w, req) {
		return
	}
	var body struct{ ResetType string }
	if !decode(w, req, &body) {
		return
	}
	if err := Reset(r.m, body.ResetType); err != nil {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, ErrPoweredOff):
			code = http.StatusConflict
		case errors.Is(err, errResetType):
			code = http.StatusBadRequest
		}
		log.Printf("reset %s: %v", body.ResetType, err)
		fail(w, code, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errResetType = errors.New("unknown ResetType, want one of " + strings.Join(resetTypes, ", "))

// Reset performs a Redfish power action.
func Reset(m *Machine, typ string) error {
	switch typ {
	case "On", "ForceOn":
		return m.On()
	case "ForceOff":
		return m.Off()
	case "GracefulShutdown":
		return m.ACPIShutdown()
	case "GracefulRestart":
		return m.Restart()
	case "ForceRestart", "PowerCycle":
		return m.PowerCycle()
	case "PushPowerButton":
		if m.Power() == PowerOff {
			return m.On()
		}
		return m.ACPIShutdown()
	case "Nmi":
		return m.NMI()
	}
	return errResetType
}
