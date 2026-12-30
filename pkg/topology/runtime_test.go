package topology

import (
	"strings"
	"testing"
)

func TestRuntimeValidation(t *testing.T) {
	for spec, want := range map[string]string{
		"nodes: [{name: a}]": "",
		"runtime: container\n  nodes: [{name: a, bmc: {}}]":                                                                                             "",
		"runtime: container\n  nodes: [{name: a, bmc: {type: ipmi}}]":                                                                                   "",
		"nodes: [{name: a, bmc: {type: ipmi, username: seventeen-letters}}]":                                                                            "16 characters",
		"runtime: podman\n  nodes: [{name: a}]":                                                                                                         "unknown runtime",
		"image: x\n  nodes: [{name: a}]":                                                                                                                "needs runtime",
		"runtime: container\n  uefi: {loader: /x}\n  nodes: [{name: a}]":                                                                                "cannot be set",
		"runtime: container\n  nodes: [{name: a, bmc: {}, gpus: [{model: X, pciID: '10de:2331', count: 16}]}]":                                          "",
		"nodes: [{name: a, bmc: {}, gpus: [{model: X, pciID: '10de:2331'}]}]":                                                                           "needs runtime",
		"runtime: container\n  nodes: [{name: a, gpus: [{model: X, pciID: '10de:2331'}]}]":                                                              "redfish BMC",
		"runtime: container\n  nodes: [{name: a, bmc: {type: ipmi}, gpus: [{model: X, pciID: '10de:2331'}]}]":                                           "redfish BMC",
		"runtime: container\n  nodes: [{name: a, gpus: [{address: '0000:01:00.0'}]}]":                                                                   "",
		"nodes: [{name: a, gpus: [{address: '0000:01:00.0'}]}]":                                                                                         "needs runtime",
		"runtime: container\n  nodes: [{name: a, gpus: [{address: '01:00.0'}]}]":                                                                        "like 0000:01:00.0",
		"runtime: container\n  nodes: [{name: a, gpus: [{address: '0000:01:00.0', count: 2}]}]":                                                         "address is a GPU of the host",
		"runtime: container\n  nodes: [{name: a, gpus: [{address: '0000:01:00.0'}]}, {name: b, gpus: [{address: '0000:01:00.0'}]}]":                     "node a already has",
		"runtime: container\n  nodes: [{name: a, bmc: {}, gpus: [{pciID: '10de:2331'}]}]":                                                               "model: is required",
		"runtime: container\n  nodes: [{name: a, bmc: {}, gpus: [{model: X, pciID: h100}]}]":                                                            "like 10de:2331",
		"runtime: container\n  nodes: [{name: a, bmc: {}, gpus: [{model: X, pciID: '10de:2331', count: -1}]}]":                                          "out of range",
		"runtime: container\n  nodes: [{name: a, bmc: {}, gpus: [{model: X, pciID: '10de:2331', memory: 80GB}]}]":                                       "whole number of MiB",
		"runtime: container\n  nodes: [{name: a, bmc: {}, gpus: [{model: X, pciID: '10de:2331', count: 9}, {model: Y, pciID: '1002:74a1', count: 9}]}]": "at most 16",
	} {
		_, err := Parse([]byte("apiVersion: bmbox.io/v1alpha1\nkind: Topology\nmetadata: {name: l}\nspec:\n  defaults: {boot: [disk]}\n  " + spec + "\n"))
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: err = %v, want %q", spec, err, want)
		}
	}
}
