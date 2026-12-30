package node

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func testMachine(t *testing.T) *Machine {
	t.Helper()
	dir := t.TempDir()
	return &Machine{override: Override{Mode: OverrideDisabled}, cfg: Config{
		Lab: "lab1", Node: "n1", UUID: "1234", CPUs: 2, MemoryBytes: 1 << 30,
		Disks: []Disk{{Path: "/d/a,b.qcow2"}, {Path: "/d/2.qcow2"}},
		NICs:  []NIC{{MAC: "52:54:00:00:00:01", Bridge: "br0"}, {MAC: "52:54:00:00:00:02", Bridge: "br1"}},
		Boot:  []string{BootNetwork, BootDisk}, StateFile: filepath.Join(dir, "state.json"),
	}}
}

func TestQEMUArgs(t *testing.T) {
	c := testMachine(t).cfg
	args := strings.Join(qemuArgs(c, "/fw/CODE.fd", "/tmp/q.sock", c.Boot, false, false), " ")
	for _, want := range []string{
		"file=/d/a,,b.qcow2",
		"id=net0,netdev=tap-net0,mac=52:54:00:00:00:01,romfile=,bootindex=1",
		"serial=n1-disk0,bootindex=2", "serial=n1-disk1,bootindex=3",
		"tap,id=tap-net1,fd=4",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in %s", want, args)
		}
	}
	if strings.Count(args, "bootindex=") != 3 {
		t.Errorf("only the first NIC network-boots: %s", args)
	}
}

func TestHostGPUsComeLast(t *testing.T) {
	c := testMachine(t).cfg
	plain := qemuArgs(c, "/fw/CODE.fd", "/tmp/q.sock", c.Boot, false, false)
	c.Passthrough = []string{"0000:41:00.0", "0000:c1:00.0"}
	args := qemuArgs(c, "/fw/CODE.fd", "/tmp/q.sock", c.Boot, false, false)
	if !slices.Equal(args[:len(plain)], plain) {
		t.Errorf("a GPU changes the other devices: %v", args)
	}
	want := []string{
		"-device", "pcie-root-port,id=gpu-port0,chassis=1", "-device", "vfio-pci,id=gpu0,host=0000:41:00.0,bus=gpu-port0",
		"-device", "pcie-root-port,id=gpu-port1,chassis=2", "-device", "vfio-pci,id=gpu1,host=0000:c1:00.0,bus=gpu-port1",
	}
	if got := args[len(plain):]; !slices.Equal(got, want) {
		t.Errorf("GPUs: %v, want %v", got, want)
	}
}

func TestSerialNumberKeepsDiskIndex(t *testing.T) {
	if got := serialNumber(strings.Repeat("n", 32), 7); len(got) != 20 || !strings.HasSuffix(got, "-disk7") {
		t.Errorf("serial = %q", got)
	}
}

func TestTapNamesFitAndDiffer(t *testing.T) {
	a, b := tapName("lab", "node", 0), tapName("lab", "node", 1)
	if a == b || len(a) > 15 {
		t.Errorf("tap names %q %q", a, b)
	}
}

func redfishServer(t *testing.T) (*Machine, func(method, path, body string) (int, string)) {
	t.Helper()
	m := testMachine(t)
	pw := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(pw, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := NewRedfish(m, BMCConfig{Username: "admin", PasswordFile: pw})
	return m, func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.SetBasicAuth("admin", "secret")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
}

func TestRedfishAuth(t *testing.T) {
	m := testMachine(t)
	pw := filepath.Join(t.TempDir(), "password")
	h := NewRedfish(m, BMCConfig{Username: "admin", PasswordFile: pw})
	try := func(path, password string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if password != "" {
			req.SetBasicAuth("admin", password)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if c := try("/redfish/v1/", ""); c != 200 {
		t.Errorf("service root needs no login, got %d", c)
	}
	if c := try("/redfish/v1/Systems", "x"); c != 401 {
		t.Errorf("no password file must refuse everyone, got %d", c)
	}
	os.WriteFile(pw, nil, 0o600)
	if c := try("/redfish/v1/Systems", " "); c != 401 {
		t.Errorf("empty password file must refuse everyone, got %d", c)
	}
	os.WriteFile(pw, []byte("one\n"), 0o600)
	if a, b, c := try("/redfish/v1/Systems", ""), try("/redfish/v1/Systems", "two"), try("/redfish/v1/Systems", "one"); a != 401 || b != 401 || c != 200 {
		t.Errorf("none/wrong/right = %d %d %d", a, b, c)
	}
	os.WriteFile(pw, []byte("two\n"), 0o600)
	if c := try("/redfish/v1/Systems", "two"); c != 200 {
		t.Errorf("a changed password must apply at once, got %d", c)
	}
}

func TestRedfishBootOverride(t *testing.T) {
	m, do := redfishServer(t)
	const sys = "/redfish/v1/Systems/1234"
	patch := func(body string) int { c, _ := do(http.MethodPatch, sys, body); return c }

	if c := patch(`{"Boot":{"BootSourceOverrideTarget":"Hdd","BootSourceOverrideEnabled":"Once"}}`); c != 200 {
		t.Fatalf("patch = %d", c)
	}
	if !slices.Equal(m.order(), []string{BootDisk, BootNetwork}) {
		t.Errorf("order = %v", m.order())
	}
	if _, body := do(http.MethodGet, sys, ""); !strings.Contains(body, `"BootSourceOverrideTarget":"Hdd"`) || !strings.Contains(body, `"PowerState":"Off"`) {
		t.Errorf("system = %s", body)
	}
	if b, _ := os.ReadFile(m.cfg.StateFile); !strings.Contains(string(b), "Once") {
		t.Errorf("override not saved: %s", b)
	}
	for _, bad := range []string{`{"Boot":{"BootSourceOverrideTarget":"Usb"}}`, `{"Boot":{"BootSourceOverrideEnabled":"x"}}`,
		`{"Boot":{"BootSourceOverrideMode":"Legacy"}}`, `{}`, `{`} {
		if c := patch(bad); c != 400 {
			t.Errorf("patch %s = %d, want 400", bad, c)
		}
	}
	if m.Override().Device != BootDisk {
		t.Error("a refused request changed the override")
	}
	patch(`{"Boot":{"BootSourceOverrideEnabled":"Disabled"}}`)
	if !slices.Equal(m.order(), m.cfg.Boot) {
		t.Errorf("order after disabling = %v", m.order())
	}
}

func TestRedfishErrors(t *testing.T) {
	_, do := redfishServer(t)
	const reset = "/redfish/v1/Systems/1234/Actions/ComputerSystem.Reset"
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/redfish/v1/Systems/other", "", 404},
		{"DELETE", "/redfish/v1/Systems", "", 405},
		{"GET", reset, "", 405},
		{"POST", reset, `{"ResetType":"Explode"}`, 400},
		{"POST", reset, `{"ResetType":"ForceRestart"}`, 409},
		{"POST", reset, `{"ResetType":"ForceOff"}`, 204},
		{"GET", "/redfish/v1/Systems/1234/EthernetInterfaces/52:54:00:00:00:02", "", 200},
	} {
		if c, body := do(tc.method, tc.path, tc.body); c != tc.want {
			t.Errorf("%s %s %s = %d, want %d: %s", tc.method, tc.path, tc.body, c, tc.want, body)
		}
	}
}

func TestRedfishSessions(t *testing.T) {
	m := testMachine(t)
	pw := filepath.Join(t.TempDir(), "password")
	os.WriteFile(pw, []byte("one\n"), 0o600)
	h := NewRedfish(m, BMCConfig{Username: "admin", PasswordFile: pw})
	now := time.Now()
	h.sessions.now = func() time.Time { return now }
	do := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("X-Auth-Token", token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	login := func(password string) (string, string, int) {
		w := do(http.MethodPost, sessions, "", `{"UserName":"admin","Password":"`+password+`"}`)
		return w.Header().Get("X-Auth-Token"), w.Header().Get("Location"), w.Code
	}
	get := func(token string) int { return do(http.MethodGet, systems, token, "").Code }

	if token, _, c := login("wrong"); c != 401 || token != "" {
		t.Errorf("wrong password = %d %q", c, token)
	}
	if c := do(http.MethodGet, sessions, "", "").Code; c != 401 {
		t.Errorf("listing sessions without a login = %d", c)
	}
	token, uri, c := login("one")
	if c != 201 || get(token) != 200 || get(token+"x") != 401 {
		t.Fatalf("login = %d, with token %d", c, get(token))
	}
	if w := do(http.MethodGet, uri, token, ""); w.Code != 200 || strings.Contains(w.Body.String(), token) {
		t.Errorf("session = %d %s", w.Code, w.Body)
	}
	// A bad token must not fall back to the password beside it.
	req := httptest.NewRequest(http.MethodGet, systems, nil)
	req.SetBasicAuth("admin", "one")
	req.Header.Set("X-Auth-Token", "bad")
	w := httptest.NewRecorder()
	if h.ServeHTTP(w, req); w.Code != 401 {
		t.Errorf("bad token with a good password = %d", w.Code)
	}
	if c := do(http.MethodDelete, uri, token, "").Code; c != 204 || get(token) != 401 {
		t.Errorf("logout = %d, then %d", c, get(token))
	}

	token, _, _ = login("one")
	os.WriteFile(pw, []byte("two\n"), 0o600)
	if get(token) != 401 {
		t.Error("a changed password must end sessions")
	}
	token, _, _ = login("two")
	now = now.Add(redfishSessionTimeout + time.Second)
	if get(token) != 401 {
		t.Error("an unused session must expire")
	}
	for range maxRedfishSessions + 5 {
		now = now.Add(time.Millisecond)
		token, _, _ = login("two")
	}
	if n := len(h.sessions.ids()); n != maxRedfishSessions || get(token) != 200 {
		t.Errorf("%d sessions, newest = %d", n, get(token))
	}
}

func TestRedfishHardware(t *testing.T) {
	_, do := redfishServer(t)
	for path, want := range map[string]string{
		"/Processors":           `"Members@odata.count":1`,
		"/Processors/CPU0":      `"TotalThreads":2`,
		"/SimpleStorage/virtio": `"Name":"n1-disk1"`,
	} {
		if c, body := do(http.MethodGet, "/redfish/v1/Systems/1234"+path, ""); c != 200 || !strings.Contains(body, want) {
			t.Errorf("%s = %d %s", path, c, body)
		}
	}
}

func TestRedfishGPUs(t *testing.T) {
	m, do := redfishServer(t)
	const sys = "/redfish/v1/Systems/1234"
	if _, body := do(http.MethodGet, sys, ""); strings.Contains(body, "PCIeDevices") {
		t.Errorf("a node without GPUs lists PCIe devices: %s", body)
	}
	m.cfg.GPUs = []GPU{
		{Model: "H100", VendorID: "10de", DeviceID: "2331", MemoryBytes: 80 << 30},
		{Model: "Other", VendorID: "abcd", DeviceID: "0001"},
	}
	for path, want := range map[string]string{
		"":                                  `"PCIeDevices@odata.count":2`,
		"/Processors":                       `"Members":[{"@odata.id":"/redfish/v1/Systems/1234/Processors/CPU0"},`,
		"/Processors/CPU0":                  `"ProcessorType":"CPU"`,
		"/Processors/GPU0":                  `"CapacityMiB":81920`,
		"/Processors/GPU1":                  `"ProcessorType":"GPU"`,
		"/PCIeDevices/GPU0":                 `"Manufacturer":"NVIDIA"`,
		"/PCIeDevices/GPU1/PCIeFunctions":   `"Members@odata.count":1`,
		"/PCIeDevices/GPU0/PCIeFunctions/0": `"DeviceId":"0x2331"`,
	} {
		if c, body := do(http.MethodGet, sys+path, ""); c != 200 || !strings.Contains(body, want) {
			t.Errorf("%s = %d %s", path, c, body)
		}
	}
	if _, body := do(http.MethodGet, sys+"/Processors/GPU1", ""); strings.Contains(body, "Total") ||
		strings.Contains(body, "Manufacturer") || strings.Contains(body, "ProcessorMemory") {
		t.Errorf("GPU1 = %s", body)
	}
	for _, path := range []string{"/Processors/GPU2", "/PCIeDevices/GPU2", "/PCIeDevices/GPU0/PCIeFunctions/1"} {
		if c, _ := do(http.MethodGet, sys+path, ""); c != 404 {
			t.Errorf("%s = %d, want 404", path, c)
		}
	}
	if c, _ := do(http.MethodDelete, sys+"/PCIeDevices/GPU0", ""); c != 405 {
		t.Errorf("DELETE = %d, want 405", c)
	}
}
