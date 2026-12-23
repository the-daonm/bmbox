package topology

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

const minimal = `
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata:
  name: lab1
spec:
  networks:
    - name: pxe
      cidr: 10.20.0.0/24
  nodes:
    - name: node1
      nics:
        - network: pxe
`

func TestParseAppliesDefaults(t *testing.T) {
	topo, err := Parse([]byte(minimal))
	if err != nil {
		t.Fatal(err)
	}
	n := topo.Spec.Nodes[0]
	if n.CPUs != DefaultCPUs || n.Memory != DefaultMemory {
		t.Errorf("cpus/memory defaults not applied: %d %s", n.CPUs, n.Memory)
	}
	if len(n.Disks) != 1 || n.Disks[0].Size != DefaultDiskSize {
		t.Errorf("disk default not applied: %+v", n.Disks)
	}
	if strings.Join(n.Boot, ",") != "network,disk" {
		t.Errorf("boot default = %v", n.Boot)
	}
	if got := topo.Spec.Networks[0].Bridge; got != "bmb-lab1-pxe" {
		t.Errorf("bridge = %q", got)
	}
	if got := topo.Spec.Storage.Path; got != "/var/lib/libvirt/bmbox/lab1" {
		t.Errorf("storage path = %q", got)
	}
	if got := topo.DomainName("node1"); got != "bmbox-lab1-node1" {
		t.Errorf("domain name = %q", got)
	}

	again, _ := Parse([]byte(minimal))
	if again.Spec.Nodes[0].NICs[0].MAC != n.NICs[0].MAC {
		t.Error("generated MAC is not deterministic")
	}
	if !strings.HasPrefix(n.NICs[0].MAC, "52:54:00:") {
		t.Errorf("MAC %q outside the QEMU OUI", n.NICs[0].MAC)
	}
}

func TestLongBridgeNameIsHashed(t *testing.T) {
	name := defaultBridgeName("a-very-long-lab", "provisioning")
	if len(name) > MaxIfNameLen || !strings.HasPrefix(name, "bmb-") {
		t.Fatalf("bad bridge name %q", name)
	}
}

func TestRejectsUnknownFields(t *testing.T) {
	_, err := Parse([]byte(minimal + "  bogus: 1\n"))
	if err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("expected unknown-field error, got %v", err)
	}
}

func TestRejectsMultipleYAMLDocuments(t *testing.T) {
	second := strings.Replace(minimal, "name: lab1", "name: lab2", 1)
	_, err := Parse([]byte(minimal + "\n---\n" + second))
	if err == nil || !strings.Contains(err.Error(), "multiple YAML documents") {
		t.Fatalf("expected multiple-document error, got %v", err)
	}
}

func TestRejectsMalformedTrailingYAMLDocument(t *testing.T) {
	_, err := Parse([]byte(minimal + "\n---\n: invalid: [\n"))
	if err == nil || !strings.Contains(err.Error(), "parse topology:") {
		t.Fatalf("expected trailing-document parse error, got %v", err)
	}
}

func TestValidationCollectsAllProblems(t *testing.T) {
	doc := `
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata:
  name: Lab_1
spec:
  networks:
    - name: pxe
      cidr: 10.0.0.0/16
    - name: pxe
      bridge: this-name-is-way-too-long
      cidr: 10.0.1.0/24
  nodes:
    - name: node1
      memory: 64MiB
      nics:
        - network: missing
        - network: pxe
          mac: 52:54:00:00:00:01
      boot: [network, cdrom]
      bmc: {type: ipmi, address: nope}
    - name: node1
      disks: []
      nics:
        - network: pxe
          mac: 52:54:00:00:00:01
`
	_, err := Parse([]byte(doc))
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
	want := []string{
		"metadata.name",
		"duplicate network",
		"exceeds the Linux limit",
		"overlaps",
		"below the minimum",
		`unknown network "missing"`,
		`unknown boot device "cdrom"`,
		"is not a valid IP address",
		"duplicate node",
		"already used by",
	}
	msg := err.Error()
	for _, w := range want {
		if !strings.Contains(msg, w) {
			t.Errorf("missing problem %q in:\n%s", w, msg)
		}
	}
}

func TestParseSize(t *testing.T) {
	cases := map[string]Size{
		"512MiB": 512 * MiB,
		"4GiB":   4 * GiB,
		"40G":    40 * GiB,
		"1GB":    1_000_000_000,
		"1024":   1024,
	}
	for in, want := range cases {
		got, err := ParseSize(in)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "4XB", "-1G"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("ParseSize(%q) succeeded", bad)
		}
	}
}

func TestParseGateway(t *testing.T) {
	for in, want := range map[string]string{
		"10.0.0.0/24":   "10.0.0.1/24",
		"10.0.0.254/24": "10.0.0.254/24",
		"fd00::/64":     "fd00::1/64",
	} {
		got, err := ParseGateway(in)
		if err != nil || got.String() != want {
			t.Errorf("ParseGateway(%q) = %v, %v; want %s", in, got, err, want)
		}
	}
	if _, err := ParseGateway("10.0.0.1/32"); err == nil {
		t.Error("expected /32 to be rejected")
	}
}

func TestExampleTopologyIsValid(t *testing.T) {
	files, err := filepath.Glob("../../examples/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no examples found: %v", err)
	}
	for _, f := range files {
		if _, err := Load(f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestBMCPortsAllowDifferentBindAddresses(t *testing.T) {
	problems := validateBMCBindings("127.0.0.1", "127.0.0.2")
	if len(problems) != 0 {
		t.Fatalf("same port on distinct addresses should be allowed, got %v", problems)
	}
}

func TestBMCPortsRejectConflictingBinds(t *testing.T) {
	for _, addresses := range [][2]string{{"127.0.0.1", "127.0.0.1"}, {"0.0.0.0", "127.0.0.1"}} {
		t.Run(addresses[0]+"-"+addresses[1], func(t *testing.T) {
			problems := validateBMCBindings(addresses[0], addresses[1])
			if len(problems) == 0 || !strings.Contains(strings.Join(problems, "\n"), "conflicts with node") {
				t.Fatalf("expected conflicting bind error, got %v", problems)
			}
		})
	}
}

func validateBMCBindings(addresses ...string) []string {
	topo := &Topology{Spec: Spec{Nodes: make([]Node, len(addresses))}}
	for i, address := range addresses {
		topo.Spec.Nodes[i] = Node{
			Name:   fmt.Sprintf("node%d", i),
			CPUs:   1,
			Memory: minMemory,
			Disks:  []Disk{{Size: minDiskSize}},
			Boot:   []string{BootDisk},
			BMC:    &BMC{Type: BMCRedfish, Address: address, Port: 8400, Username: "admin"},
		}
	}
	v := &validator{}
	topo.validateNodes(v)
	return v.problems
}

func TestBMCPortsAutoAssigned(t *testing.T) {
	doc := `
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: lab1}
spec:
  networks: [{name: pxe}]
  nodes:
    - {name: a, nics: [{network: pxe}], bmc: {type: redfish}}
    - {name: b, nics: [{network: pxe}], bmc: {type: redfish, port: 8301}}
    - {name: c, nics: [{network: pxe}], bmc: {type: redfish}}
    - {name: d, nics: [{network: pxe}], bmc: {type: ipmi}}
`
	topo, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := []int{8300, 8301, 8302, 6330}
	for i, n := range topo.Spec.Nodes {
		if n.BMC.Port != want[i] {
			t.Errorf("node %s port = %d, want %d", n.Name, n.BMC.Port, want[i])
		}
		if n.BMC.Address != DefaultBMCAddress {
			t.Errorf("node %s address = %q", n.Name, n.BMC.Address)
		}
	}
}

func TestExternalNetworkNeedsBridge(t *testing.T) {
	doc := `
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: lab1}
spec:
  networks: [{name: prov, external: true}]
  nodes: [{name: a, nics: [{network: prov}]}]
`
	_, err := Parse([]byte(doc))
	if err == nil || !strings.Contains(err.Error(), "required for an external network") {
		t.Fatalf("expected external bridge error, got %v", err)
	}
}

func TestValidateLabName(t *testing.T) {
	if err := ValidateLabName("demo-1"); err != nil {
		t.Errorf("demo-1: %v", err)
	}
	for _, bad := range []string{"", "..", "../..", "a/b", ".", "Demo", "-a", "labs", "tools"} {
		if ValidateLabName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestBMCPasswordSources(t *testing.T) {
	base := `apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: lab1}
spec:
  nodes:
    - name: n1
      boot: [disk]
      bmc: %s
`
	for bmc, want := range map[string]string{
		`{type: redfish, password: a, passwordEnv: B}`:  "set only one of",
		`{type: redfish, passwordFile: relative/pw}`:    "must be an absolute path",
		`{type: redfish, passwordEnv: "1BAD"}`:          "not a valid environment variable name",
		`{type: ipmi, password: 123456789012345678901}`: "longer than the 20 characters",
	} {
		_, err := Parse([]byte(fmt.Sprintf(base, bmc)))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", bmc, err, want)
		}
	}
	tp, err := Parse([]byte(fmt.Sprintf(base, `{type: redfish, passwordEnv: LAB_BMC_PW}`)))
	if err != nil {
		t.Fatal(err)
	}
	if b := tp.Spec.Nodes[0].BMC; b.Password != "" || b.PasswordEnv != "LAB_BMC_PW" {
		t.Errorf("bmc = %+v (no default password expected)", b)
	}
}

func TestBMCTLSDefaults(t *testing.T) {
	base := `apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: lab1}
spec:
  nodes:
    - name: n1
      boot: [disk]
      bmc: %s
`
	tp, err := Parse([]byte(fmt.Sprintf(base, `{type: redfish}`)))
	if err != nil || !tp.Spec.Nodes[0].BMC.UseTLS() {
		t.Fatalf("redfish defaults to TLS: %v", err)
	}
	tp, err = Parse([]byte(fmt.Sprintf(base, `{type: redfish, tls: false}`)))
	if err != nil || tp.Spec.Nodes[0].BMC.UseTLS() {
		t.Fatalf("tls: false: %v", err)
	}
	if tp, err = Parse([]byte(fmt.Sprintf(base, `{type: ipmi}`))); err != nil || tp.Spec.Nodes[0].BMC.UseTLS() {
		t.Fatalf("ipmi: %v", err)
	}
	if _, err = Parse([]byte(fmt.Sprintf(base, `{type: ipmi, tls: true}`))); err == nil || !strings.Contains(err.Error(), "Redfish BMCs only") {
		t.Fatalf("ipmi with tls: %v", err)
	}
}
