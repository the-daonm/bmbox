package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/the-daonm/bmbox/pkg/topology"
	"github.com/the-daonm/bmbox/pkg/workspace"
)

func TestLoadPreviousStateRejectsCorruptState(t *testing.T) {
	t.Setenv(workspace.EnvHome, t.TempDir())
	ws, err := workspace.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.SaveState(&workspace.LabState{Lab: "lab1"}); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(ws.LabDir("lab1"), "state.json")
	if err := os.WriteFile(statePath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPreviousState(ws, "lab1"); err == nil || !strings.Contains(err.Error(), "load previous state") {
		t.Fatalf("corrupt state should fail before topology is replaced, got %v", err)
	}
}

func TestOtherLabNeedsSafelyRejectsCorruptState(t *testing.T) {
	t.Setenv(workspace.EnvHome, t.TempDir())
	ws, err := workspace.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.SaveState(&workspace.LabState{Lab: "lab1"}); err != nil {
		t.Fatal(err)
	}
	if err := ws.SaveState(&workspace.LabState{Lab: "lab2"}); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(ws.LabDir("lab2"), "state.json")
	if err := os.WriteFile(statePath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	needed, err := otherLabNeeds(ws, "lab1", "net/ipv4/ip_forward")
	if err == nil || needed {
		t.Fatalf("corrupt other lab state = needed %v, err %v", needed, err)
	}
}

func TestOtherLabNeedsDetectsSharedSysctl(t *testing.T) {
	t.Setenv(workspace.EnvHome, t.TempDir())
	ws, err := workspace.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.SaveState(&workspace.LabState{Lab: "lab1"}); err != nil {
		t.Fatal(err)
	}
	if err := ws.SaveState(&workspace.LabState{Lab: "lab2", Sysctls: []workspace.SysctlState{{Key: "net/ipv4/ip_forward", Old: "0", New: "1"}}}); err != nil {
		t.Fatal(err)
	}
	needed, err := otherLabNeeds(ws, "lab1", "net/ipv4/ip_forward")
	if err != nil || !needed {
		t.Fatalf("shared sysctl = needed %v, err %v", needed, err)
	}
}

func TestPrevNetworkUsesLoadedState(t *testing.T) {
	prev := &workspace.LabState{Networks: []workspace.NetworkState{{Name: "pxe", Bridge: "br-pxe", Created: true}}}
	got := prevNetwork(prev, "pxe")
	if got == nil || !got.Created || got.Bridge != "br-pxe" {
		t.Fatalf("prev network = %+v", got)
	}
	if prevNetwork(prev, "missing") != nil {
		t.Fatal("missing network should return nil")
	}
}

func TestMergePreviousKeepsHistoryOnFailure(t *testing.T) {
	prev := &workspace.LabState{
		Pool:     workspace.PoolState{Name: "bmbox-lab1"},
		Networks: []workspace.NetworkState{{Name: "pxe", Created: true}},
		Nodes:    []workspace.NodeState{{Name: "a"}, {Name: "b"}},
	}
	st := &workspace.LabState{Nodes: []workspace.NodeState{{Name: "a", UUID: "new"}}}
	mergePrevious(st, prev)
	if len(st.Networks) != 1 || !st.Networks[0].Created || len(st.Nodes) != 2 || st.Nodes[0].UUID != "new" || st.Pool.Name == "" {
		t.Errorf("merged state = %+v", st)
	}
}

func TestPlanDestroyMergesStateTopologyAndHost(t *testing.T) {
	topo, err := topology.Parse([]byte(`
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: lab1}
spec:
  networks: [{name: pxe}, {name: ext, bridge: br-ext, external: true}]
  nodes:
    - {name: a, nics: [{network: pxe}]}
    - {name: b, nics: [{network: pxe}], disks: [{size: 1G}, {size: 2G}]}
`))
	if err != nil {
		t.Fatal(err)
	}
	st := &workspace.LabState{
		Lab:      "lab1",
		Pool:     workspace.PoolState{Name: "bmbox-lab1", Path: "/p"},
		Nodes:    []workspace.NodeState{{Name: "a"}},
		Networks: []workspace.NetworkState{{Name: "pxe", Bridge: "bmb-lab1-pxe", Created: true}},
	}
	host := discovered{
		nodes:   []string{"old"}, // removed from topology, still defined
		units:   map[string]string{"gone": "bmbox-lab1-gone-bmc.service"},
		bridges: map[string]string{"stale": "bmb-lab1-stale"},
	}
	p := planDestroy("lab1", topo, st, host)

	if got := strings.Join(p.nodes, ","); got != "a,b,old,gone" {
		t.Errorf("nodes = %s", got)
	}
	if p.pool.Path != "/p" {
		t.Errorf("pool from state not preferred: %+v", p.pool)
	}
	var nets []string
	for _, n := range p.networks {
		nets = append(nets, n.Name+"="+n.Bridge)
	}
	if got := strings.Join(nets, ","); got != "pxe=bmb-lab1-pxe,ext=br-ext,stale=bmb-lab1-stale" {
		t.Errorf("networks = %s", got)
	}
}

func TestPlanDestroyKeepsStaleAndCurrentNetworkMetadata(t *testing.T) {
	topo, err := topology.Parse([]byte(`
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: lab1}
spec:
  networks:
    - {name: pxe, bridge: bmb-lab1-pxe-new}
  nodes:
    - {name: a, boot: [disk], nics: [{network: pxe}]}
`))
	if err != nil {
		t.Fatal(err)
	}
	st := &workspace.LabState{Networks: []workspace.NetworkState{{
		Name: "pxe", Bridge: "bmb-lab1-pxe-old", Created: true, External: true,
	}}}
	host := discovered{bridges: map[string]string{"pxe": "bmb-lab1-pxe-host"}}

	p := planDestroy("lab1", topo, st, host)
	got := map[string]workspace.NetworkState{}
	for _, n := range p.networks {
		got[n.Bridge] = n
	}
	if len(got) != 3 {
		t.Fatalf("planned networks = %+v", p.networks)
	}
	if !got["bmb-lab1-pxe-old"].External {
		t.Fatal("stale network must remain external from prior state")
	}
	if got["bmb-lab1-pxe-new"].External {
		t.Fatal("current topology external=false must override stale external=true")
	}
	if got["bmb-lab1-pxe-host"].External {
		t.Fatal("discovered host network must not inherit stale external=true")
	}
}

func TestOwnsVolume(t *testing.T) {
	owned := ownsVolume([]string{"node1", "n-2"})
	for v, want := range map[string]bool{
		"node1-disk0.qcow2":  true,
		"node1-disk12.qcow2": true,
		"node1-VARS.fd":      true,
		"n-2-disk0.qcow2":    true,
		"node1-diskX.qcow2":  false,
		"node1-disk.qcow2":   false,
		"node3-disk0.qcow2":  false,
		"backup.qcow2":       false,
	} {
		if owned(v) != want {
			t.Errorf("owned(%q) = %v, want %v", v, !want, want)
		}
	}
}
