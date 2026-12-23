package node

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

var (
	errMediaURL  = errors.New("the image must be an http or https URL")
	errMediaBusy = errors.New("another image is being inserted")
)

// Media is what the virtual CD drive holds. Like on many BMCs it is gone
// when the BMC restarts, which is when the node's container does.
type Media struct {
	Image string // URL without its password, "" when the drive is empty
	Name  string
}

// Media returns what is in the CD drive.
func (m *Machine) Media() Media {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.media
}

// InsertMedia downloads an image and puts it in the CD drive, in place of
// what it holds. The node can be on or off. It is a copy because QEMU can
// only read from HTTP servers that support ranges.
func (m *Machine) InsertMedia(ctx context.Context, image, user, password string, verify bool) error {
	u, err := url.Parse(image)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return errMediaURL
	}
	if !m.inserting.TryLock() {
		return errMediaBusy
	}
	defer m.inserting.Unlock()
	tmp := m.cfg.Media + ".tmp"
	defer os.Remove(tmp)
	if err := download(ctx, u, user, password, verify, tmp); err != nil {
		return fmt.Errorf("download the image: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// A running QEMU keeps reading the old file until it is told.
	if err := os.Rename(tmp, m.cfg.Media); err != nil {
		return err
	}
	if m.running() {
		if _, err := m.proc.qmp.run("blockdev-change-medium", map[string]any{
			"id": cdDevice, "filename": m.cfg.Media, "format": "raw", "read-only-mode": "read-only", "force": true}); err != nil {
			os.Remove(m.cfg.Media)
			m.media = Media{}
			return err
		}
	}
	m.media = Media{Image: u.Redacted(), Name: filepath.Base(u.Path)}
	log.Printf("inserted %s", m.media.Image)
	return nil
}

// EjectMedia empties the CD drive, even if the guest locked it.
func (m *Machine) EjectMedia() error {
	if !m.inserting.TryLock() {
		return errMediaBusy
	}
	defer m.inserting.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.media == (Media{}) {
		return nil
	}
	if m.running() {
		if _, err := m.proc.qmp.run("eject", map[string]any{"id": cdDevice, "force": true}); err != nil {
			return err
		}
	}
	if err := os.Remove(m.cfg.Media); err != nil && !os.IsNotExist(err) {
		return err
	}
	log.Printf("ejected %s", m.media.Image)
	m.media = Media{}
	return nil
}

// download saves a URL to a file. The caller's context ends it: a client
// that hangs up does not leave a download behind.
func download(ctx context.Context, u *url.URL, user, password string, verify bool, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	if user != "" {
		req.SetBasicAuth(user, password)
	}
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Second,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: !verify, MinVersion: tls.VersionTLS12}}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", u.Host, resp.Status)
	}
	// Do not fill the host's disk with something that will not fit.
	var fs syscall.Statfs_t
	if err := syscall.Statfs(filepath.Dir(path), &fs); err != nil {
		return err
	}
	if free := int64(fs.Bavail) * int64(fs.Bsize); resp.ContentLength > free {
		return fmt.Errorf("it has %d MiB, and only %d MiB are free on the host", resp.ContentLength>>20, free>>20)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n == 0 {
		err = errors.New("it is empty")
	}
	return err
}
