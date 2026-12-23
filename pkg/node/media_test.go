package node

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRedfishVirtualMedia(t *testing.T) {
	m, do := redfishServer(t)
	if c, _ := do(http.MethodGet, virtualMedia, ""); c != 404 {
		t.Errorf("a node without a CD drive has virtual media: %d", c)
	}
	if c, _ := do(http.MethodPatch, "/redfish/v1/Systems/1234", `{"Boot":{"BootSourceOverrideTarget":"Cd"}}`); c != 400 {
		t.Errorf("boot from a missing CD drive = %d", c)
	}
	m.cfg.Media = filepath.Join(t.TempDir(), "n1-media.iso")
	release := make(chan struct{})
	started := make(chan struct{})
	files := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		user, pw, _ := req.BasicAuth()
		switch {
		case req.URL.Path == "/empty.iso":
		case req.URL.Path == "/slow.iso":
			close(started)
			<-release
			w.Write([]byte("slow"))
		case req.URL.Path == "/huge.iso":
			w.Header().Set("Content-Length", "9000000000000000000")
		case req.URL.Path == "/private.iso" && (user != "u" || pw != "p"):
			w.WriteHeader(http.StatusUnauthorized)
		case strings.HasSuffix(req.URL.Path, ".iso"):
			w.Write([]byte(req.URL.Path))
		default:
			http.NotFound(w, req)
		}
	})
	web, tlsWeb := httptest.NewServer(files), httptest.NewTLSServer(files)
	defer web.Close()
	defer tlsWeb.Close()
	insert := func(body string) (int, string) { return do(http.MethodPost, mediaInsert, body) }
	expect := func(what, inserted string) {
		t.Helper()
		_, doc := do(http.MethodGet, virtualCD, "")
		data, _ := os.ReadFile(m.cfg.Media)
		if string(data) != inserted || strings.Contains(doc, `"Inserted":true`) != (inserted != "") {
			t.Errorf("%s: drive holds %q: %s", what, data, doc)
		}
		if _, err := os.Stat(m.cfg.Media + ".tmp"); err == nil {
			t.Errorf("%s: left a partial download", what)
		}
	}

	if c, b := insert(`{"Image":"` + web.URL + `/a.iso"}`); c != 204 {
		t.Fatalf("insert = %d %s", c, b)
	}
	expect("insert", "/a.iso")
	for what, body := range map[string]string{
		"missing":          `{"Image":"` + web.URL + `/nothing"}`,
		"empty":            `{"Image":"` + web.URL + `/empty.iso"}`,
		"too big":          `{"Image":"` + web.URL + `/huge.iso"}`,
		"no password":      `{"Image":"` + web.URL + `/private.iso"}`,
		"local file":       `{"Image":"file:///etc/shadow"}`,
		"no URL":           `{}`,
		"writable":         `{"Image":"` + web.URL + `/b.iso","WriteProtected":false}`,
		"untrusted server": `{"Image":"` + tlsWeb.URL + `/b.iso"}`,
	} {
		if c, _ := insert(body); c != 400 {
			t.Errorf("%s = %d", what, c)
		}
		expect(what, "/a.iso") // still the old one
	}
	if c, b := insert(`{"Image":"` + web.URL + `/private.iso","UserName":"u","Password":"p"}`); c != 204 {
		t.Errorf("with a password = %d %s", c, b)
	}
	expect("replaced", "/private.iso")
	if c, b := do(http.MethodPatch, virtualCD, `{"VerifyCertificate":false}`); c != 200 || !strings.Contains(b, `"VerifyCertificate":false`) {
		t.Errorf("patch = %d %s", c, b)
	}
	if c, b := insert(`{"Image":"` + strings.Replace(tlsWeb.URL, "://", "://u:secret@", 1) + `/private2.iso"}`); c != 204 {
		t.Errorf("any certificate = %d %s", c, b)
	}
	if _, b := do(http.MethodGet, virtualCD, ""); strings.Contains(b, "secret") {
		t.Errorf("the password shows: %s", b)
	}
	// Without a body, as sushy does.
	for range 2 {
		if c, b := do(http.MethodPost, mediaEject, ""); c != 204 {
			t.Errorf("eject = %d %s", c, b)
		}
		expect("eject", "")
	}

	done := make(chan int)
	go func() { c, _ := insert(`{"Image":"` + web.URL + `/slow.iso"}`); done <- c }()
	<-started
	if c, _ := insert(`{"Image":"` + web.URL + `/a.iso"}`); c != 409 {
		t.Errorf("second insert at once = %d", c)
	}
	power := make(chan string)
	go func() { power <- m.Power() }()
	select {
	case <-power:
	case <-time.After(5 * time.Second):
		t.Error("a download blocks power control")
	}
	close(release)
	if c := <-done; c != 204 {
		t.Errorf("slow insert = %d", c)
	}
}

func TestCDDrive(t *testing.T) {
	c := testMachine(t).cfg
	args := func(media bool) string {
		return strings.Join(qemuArgs(c, "/fw", "/q", []string{BootCD, BootDisk}, false, media), " ")
	}
	if a := args(false); strings.Contains(a, "ide-cd") {
		t.Errorf("no drive wanted: %s", a)
	}
	c.Media = "/d/n1,x.iso"
	if a := args(false); !strings.Contains(a, "ide-cd,bus=ide.0,id=cd0,drive=cdrom,bootindex=1") || strings.Contains(a, ".iso") {
		t.Errorf("empty drive: %s", a)
	}
	if a := args(true); !strings.Contains(a, "file=/d/n1,,x.iso") || !strings.Contains(a, "serial=n1-disk0,bootindex=2") {
		t.Errorf("drive with an image: %s", a)
	}
}
