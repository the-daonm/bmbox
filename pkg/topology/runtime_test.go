package topology

import (
	"strings"
	"testing"
)

func TestRuntimeValidation(t *testing.T) {
	for spec, want := range map[string]string{
		"nodes: [{name: a}]": "",
		"runtime: container\n  nodes: [{name: a, bmc: {}}]":                  "",
		"runtime: container\n  nodes: [{name: a, bmc: {type: ipmi}}]":        "ipmi is not available",
		"runtime: podman\n  nodes: [{name: a}]":                              "unknown runtime",
		"nodes: [{name: a, bmc: {type: ipmi, username: seventeen-letters}}]": "16 characters",
		"image: x\n  nodes: [{name: a}]":                                     "needs runtime",
		"runtime: container\n  uefi: {loader: /x}\n  nodes: [{name: a}]":     "cannot be set",
	} {
		_, err := Parse([]byte("apiVersion: bmbox.io/v1alpha1\nkind: Topology\nmetadata: {name: l}\nspec:\n  defaults: {boot: [disk]}\n  " + spec + "\n"))
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: err = %v, want %q", spec, err, want)
		}
	}
}
