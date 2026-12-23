package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestConcurrentWritesUseUniqueTempFiles(t *testing.T) {
	ws := &Workspace{Root: t.TempDir(), uid: -1, gid: -1}
	path := filepath.Join(ws.Root, "lab", "state.json")
	var wg sync.WaitGroup
	var mu sync.Mutex
	var writeErrs []error
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			payload := []byte(strings.Repeat("x", i+1))
			if err := ws.WriteFile(path, payload); err != nil {
				mu.Lock()
				writeErrs = append(writeErrs, err)
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if len(writeErrs) != 0 {
		t.Fatalf("concurrent writes: %v", writeErrs)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("final state missing: %v", err)
	}
	matches, err := filepath.Glob(path + ".tmp-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("atomic temp files left behind: %v", matches)
	}
}

func TestLockIsExclusivePerLab(t *testing.T) {
	ws := &Workspace{Root: t.TempDir(), uid: -1, gid: -1}
	unlock, err := ws.Lock("lab1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Lock("lab1"); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second lock: %v", err)
	}
	other, err := ws.Lock("lab2")
	if err != nil {
		t.Fatalf("other lab blocked: %v", err)
	}
	other()
	unlock()
	again, err := ws.Lock("lab1")
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	again()
}

func TestToolsRoundTrip(t *testing.T) {
	ws := &Workspace{Root: t.TempDir(), uid: -1, gid: -1}
	want := Tools{SushyEmulator: "/venv/bin/sushy-emulator", VBMC: "/venv/bin/vbmc"}
	if err := ws.SaveTools(want); err != nil {
		t.Fatal(err)
	}
	if got, err := ws.LoadTools(); err != nil || got != want {
		t.Errorf("LoadTools = %+v, %v", got, err)
	}
}

func TestLoadToolsReportsCorruptConfig(t *testing.T) {
	for _, data := range []string{"{", "null"} {
		t.Run(data, func(t *testing.T) {
			ws := &Workspace{Root: t.TempDir(), uid: -1, gid: -1}
			if err := ws.WriteFile(ws.toolsPath(), []byte(data)); err != nil {
				t.Fatal(err)
			}

			if _, err := ws.LoadTools(); err == nil || !strings.Contains(err.Error(), ws.toolsPath()) {
				t.Fatalf("LoadTools error = %v, want path-specific parse error", err)
			}
		})
	}
}

func TestSaveToolsDoesNotOverwriteCorruptConfig(t *testing.T) {
	ws := &Workspace{Root: t.TempDir(), uid: -1, gid: -1}
	corrupt := []byte("not json")
	if err := ws.WriteFile(ws.toolsPath(), corrupt); err != nil {
		t.Fatal(err)
	}

	if err := ws.SaveTools(Tools{VBMC: "/venv/bin/vbmc"}); err == nil {
		t.Fatal("SaveTools accepted a corrupt existing config")
	}
	got, err := os.ReadFile(ws.toolsPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(corrupt) {
		t.Fatalf("SaveTools replaced corrupt config with %q", got)
	}
}

func TestStateVersion(t *testing.T) {
	ws := &Workspace{Root: t.TempDir(), uid: -1, gid: -1}
	if err := ws.SaveState(&LabState{Lab: "lab1"}); err != nil {
		t.Fatal(err)
	}
	st, err := ws.LoadState("lab1")
	if err != nil || st.Version != StateVersion {
		t.Fatalf("saved state: %+v, %v", st, err)
	}

	// A state from before versioning loads as the current version.
	if err := ws.WriteFile(ws.statePath("old"), []byte(`{"lab":"old","nodes":[{"name":"n1"}]}`)); err != nil {
		t.Fatal(err)
	}
	st, err = ws.LoadState("old")
	if err != nil || st.Version != StateVersion || len(st.Nodes) != 1 {
		t.Fatalf("unversioned state: %+v, %v", st, err)
	}

	// A state from a newer bmbox is refused.
	if err := ws.WriteFile(ws.statePath("new"), []byte(`{"version":99,"lab":"new"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.LoadState("new"); err == nil || !strings.Contains(err.Error(), "newer bmbox") {
		t.Fatalf("newer state: %v", err)
	}
}

func TestLegacyLabIsMovedOnLock(t *testing.T) {
	root, legacy := t.TempDir(), t.TempDir()
	old := &Workspace{Root: legacy, uid: -1, gid: -1}
	if err := old.SaveState(&LabState{Lab: "lab1"}); err != nil {
		t.Fatal(err)
	}
	if err := old.WriteFile(old.BMCDir("lab1", "n1")+"/sushy.conf", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := old.SaveTools(Tools{VBMC: "/venv/bin/vbmc"}); err != nil {
		t.Fatal(err)
	}

	ws := &Workspace{Root: root, legacy: legacy, uid: -1, gid: -1}
	if labs, _ := ws.Labs(); len(labs) != 1 || labs[0] != "lab1" {
		t.Fatalf("Labs = %v", labs)
	}
	if got := ws.LabDir("lab1"); got != legacy+"/labs/lab1" {
		t.Fatalf("before the move LabDir = %s", got)
	}
	if got, err := ws.LoadTools(); err != nil || got.VBMC != "/venv/bin/vbmc" {
		t.Fatalf("legacy tools not read: %+v, %v", got, err)
	}

	unlock, err := ws.Lock("lab1")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if got := ws.LabDir("lab1"); got != root+"/labs/lab1" {
		t.Fatalf("after the move LabDir = %s", got)
	}
	if st, err := ws.LoadState("lab1"); err != nil || st == nil {
		t.Fatalf("moved state: %v, %v", st, err)
	}
	if exists(ws.BMCDir("lab1", "n1")) {
		t.Error("BMC dir was copied; up must regenerate it")
	}
	if !exists(legacy + "/labs/lab1") {
		t.Fatal("legacy copy removed before up re-pointed the BMCs")
	}
	if err := ws.RemoveLegacyLab("lab1"); err != nil || exists(legacy+"/labs/lab1") {
		t.Fatalf("RemoveLegacyLab: %v", err)
	}
	if labs, _ := ws.Labs(); len(labs) != 1 {
		t.Fatalf("Labs after the move = %v", labs)
	}
}

func TestRemoveLabRemovesLegacyCopy(t *testing.T) {
	root, legacy := t.TempDir(), t.TempDir()
	ws := &Workspace{Root: root, legacy: legacy, uid: -1, gid: -1}
	for _, w := range []*Workspace{{Root: legacy, uid: -1, gid: -1}, {Root: root, uid: -1, gid: -1}} {
		if err := w.SaveState(&LabState{Lab: "lab1"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ws.RemoveLab("lab1"); err != nil {
		t.Fatal(err)
	}
	if labs, _ := ws.Labs(); len(labs) != 0 {
		t.Fatalf("Labs after RemoveLab = %v", labs)
	}
}
