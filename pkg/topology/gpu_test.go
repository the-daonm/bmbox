package topology

import (
	"slices"
	"strings"
	"testing"
)

func TestDefaultGPUs(t *testing.T) {
	const head = `
apiVersion: bmbox.io/v1alpha1
kind: Topology
metadata: {name: l}
spec:
  runtime: container
  defaults:
    boot: [disk]
    gpus: [{model: A, pciID: "10de:2331"}]
  nodes:
`
	topo, err := Parse([]byte(head + `
    - {name: inherits, bmc: {}}
    - {name: also, bmc: {}}
    - {name: own, bmc: {}, gpus: [{model: B, pciID: "1002:74a1", count: 4}]}
    - {name: none, gpus: []}
`))
	if err != nil {
		t.Fatal(err)
	}
	a, b := GPU{Model: "A", PCIID: "10de:2331", Count: 1}, GPU{Model: "B", PCIID: "1002:74a1", Count: 4}
	for i, want := range [][]GPU{{a}, {a}, {b}, {}} {
		if n := topo.Spec.Nodes[i]; !slices.Equal(n.GPUs, want) {
			t.Errorf("%s: GPUs = %+v, want %+v", n.Name, n.GPUs, want)
		}
	}
	if _, err := Parse([]byte(head + "    - {name: a, bmc: {type: ipmi}}\n")); err == nil || !strings.Contains(err.Error(), "gpus: []") {
		t.Errorf("inherited by a node that cannot list them: %v", err)
	}
	host := strings.Replace(head, `{model: A, pciID: "10de:2331"}`, `{address: "0000:01:00.0"}`, 1)
	if _, err := Parse([]byte(host + "    - {name: a}\n    - {name: b}\n")); err == nil || !strings.Contains(err.Error(), "node a already has") {
		t.Errorf("one GPU of the host for two nodes: %v", err)
	}
}
