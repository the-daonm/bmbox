package engine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadLeaseAddressesRejectsUnreadableFile(t *testing.T) {
	path := t.TempDir()
	_, err := readLeaseAddresses(path, time.Now())
	if err == nil {
		t.Fatal("unreadable lease file should return an error")
	}
}

func TestReadLeaseAddressesFiltersExpiredLeases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "leases")
	content := "100 52:54:00:aa:00:01 10.20.0.10 n1 *\n" +
		"200 52:54:00:aa:00:02 10.20.0.20 n2 *\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	leases, err := readLeaseAddresses(path, time.Unix(150, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := leases["52:54:00:aa:00:01"]; ok {
		t.Fatal("expired lease must not be reported")
	}
	if got := leases["52:54:00:aa:00:02"]; got != "10.20.0.20" {
		t.Fatalf("active lease = %q", got)
	}
}
