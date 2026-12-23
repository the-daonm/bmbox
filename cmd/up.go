package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/the-daonm/bmbox/pkg/bmc"
	"github.com/the-daonm/bmbox/pkg/engine"
	"github.com/the-daonm/bmbox/pkg/netboot"
	"github.com/the-daonm/bmbox/pkg/topology"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

var (
	sushyPath   string
	vbmcPath    string
	dnsmasqPath string
	ipxePath    string
	prune       bool
)

var upCmd = &cobra.Command{
	Use:   "up",
	Short: "Create the lab: networks, nodes (powered off) and their BMCs",
	Long: `up creates the Linux bridges, the storage pool, one sparse qcow2 per disk and
a private UEFI NVRAM per node, defines each node in libvirt in the SHUTOFF
state, starts the lab's dnsmasq (DHCP and iPXE netboot) when a network has
dhcp, then one emulated BMC (Redfish or IPMI) per node, all as systemd
units. Running it again converges to the topology without wiping existing
disks or NVRAM. With --lab and no --file, it re-applies the topology the
lab's last up saved; the boot unit up installs does this after a reboot.
Requires root.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ws, err := workspace.Open()
		if err != nil {
			return fmt.Errorf("open workspace: %w", err)
		}
		t, raw, err := upTopology(cmd, ws)
		if err != nil {
			return err
		}
		// Tool paths: flag, then environment, then what worked last time.
		tools, err := ws.LoadTools()
		if err != nil {
			return err
		}
		sushy := firstNonEmpty(sushyPath, os.Getenv(bmc.EnvSushyEmulator), tools.SushyEmulator)
		vbmc := firstNonEmpty(vbmcPath, os.Getenv(bmc.EnvVBMC), tools.VBMC)
		dnsmasq := firstNonEmpty(dnsmasqPath, os.Getenv(netboot.EnvDnsmasq), tools.Dnsmasq)
		ipxe := firstNonEmpty(ipxePath, os.Getenv(netboot.EnvIPXE), tools.IPXE)

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		st, err := engine.Up(ctx, t, raw, ws, engine.Options{
			LibvirtURI: libvirtURI, Out: progress(),
			SushyEmulator: sushy, VBMC: vbmc, Dnsmasq: dnsmasq, IPXE: ipxe, Prune: prune,
		})
		if err != nil {
			return err
		}
		if err := ws.SaveTools(workspace.Tools{SushyEmulator: sushy, VBMC: vbmc, Dnsmasq: dnsmasq, IPXE: ipxe}); err != nil {
			fmt.Fprintln(os.Stderr, "warning: could not remember tool paths:", err)
		}
		fmt.Fprintf(progress(), "\nLab %q is up: %d network(s), %d node(s). State: %s\n",
			st.Lab, len(st.Networks), len(st.Nodes), ws.LabDir(st.Lab))
		return nil
	},
}

// upTopology is the topology up applies: --file, else the snapshot of
// --lab, else topology.yaml.
func upTopology(cmd *cobra.Command, ws *workspace.Workspace) (*topology.Topology, []byte, error) {
	if labFlag != "" {
		if err := topology.ValidateLabName(labFlag); err != nil {
			return nil, nil, fmt.Errorf("--lab: %w", err)
		}
	}
	if labFlag == "" || cmd.Flags().Changed("file") {
		t, raw, err := loadTopology()
		if err == nil && labFlag != "" && t.Metadata.Name != labFlag {
			return nil, nil, fmt.Errorf("--lab %s does not match %s (lab %q)", labFlag, topologyFile, t.Metadata.Name)
		}
		return t, raw, err
	}
	raw, err := ws.LoadTopology(labFlag)
	if os.IsNotExist(err) {
		return nil, nil, fmt.Errorf("lab %q has no saved topology in %s: run up with --file first", labFlag, ws.LabDir(labFlag))
	}
	if err != nil {
		return nil, nil, err
	}
	t, err := topology.Parse(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("saved topology of lab %s: %w", labFlag, err)
	}
	return t, raw, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func init() {
	upCmd.Flags().StringVar(&sushyPath, "sushy-emulator", "", "path to sushy-emulator (default: $"+bmc.EnvSushyEmulator+", last used, or PATH)")
	upCmd.Flags().StringVar(&vbmcPath, "vbmc", "", "path to vbmc, used to find virtualbmc's python (default: $"+bmc.EnvVBMC+", last used, or PATH)")
	upCmd.Flags().StringVar(&dnsmasqPath, "dnsmasq", "", "path to dnsmasq (default: $"+netboot.EnvDnsmasq+", last used, PATH or /usr/sbin)")
	upCmd.Flags().StringVar(&ipxePath, "ipxe", "", "path to the iPXE UEFI binary, e.g. snponly.efi (default: $"+netboot.EnvIPXE+", last used, or distribution paths)")
	upCmd.Flags().StringVar(&labFlag, "lab", "", "re-apply the topology saved by this lab's last up (when --file is not given)")
	upCmd.Flags().BoolVar(&prune, "prune", false, "remove nodes, BMCs, disks and networks of this lab that are no longer in the topology")
	rootCmd.AddCommand(upCmd)
}
