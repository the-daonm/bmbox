package bmc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolvePassword(t *testing.T) {
	dir := t.TempDir()
	w := &dirWriter{secrets: map[string]bool{}}

	gen, generated, err := ResolvePassword(dir, "", w)
	if err != nil || !generated || len(gen) != generatedLen || !w.secrets["password"] {
		t.Fatalf("generate: %q generated=%v err=%v secrets=%v", gen, generated, err, w.secrets)
	}
	again, generated, err := ResolvePassword(dir, "", w)
	if err != nil || generated || again != gen {
		t.Fatalf("second run must reuse the stored password: %q generated=%v err=%v", again, generated, err)
	}
	given, _, err := ResolvePassword(dir, "s3cret", w)
	if err != nil || given != "s3cret" {
		t.Fatalf("given: %q, %v", given, err)
	}
	if stored, _ := ReadPassword(dir); stored != "s3cret" {
		t.Errorf("stored = %q, want the given password", stored)
	}
	// Dropping the password from the topology keeps the last one.
	if kept, _, _ := ResolvePassword(dir, "", w); kept != "s3cret" {
		t.Errorf("kept = %q", kept)
	}
}

func TestResolvePasswordDoesNotReplaceUnreadablePassword(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(PasswordPath(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	w := &dirWriter{secrets: map[string]bool{}}

	if _, _, err := ResolvePassword(dir, "", w); err == nil {
		t.Fatal("expected error reading password path that is a directory")
	}
	if w.secrets[filepath.Base(PasswordPath(dir))] {
		t.Fatal("attempted to replace unreadable password")
	}
}

func TestResolvePasswordRequiresExplicitReplacementForEmptyPassword(t *testing.T) {
	dir := t.TempDir()
	path := PasswordPath(dir)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w := &dirWriter{secrets: map[string]bool{}}

	if _, generated, err := ResolvePassword(dir, "", w); err == nil || generated {
		t.Fatalf("empty stored password should not be silently replaced: generated=%v err=%v", generated, err)
	}
	if w.secrets[filepath.Base(path)] {
		t.Fatal("empty stored password was replaced without an explicit value")
	}

	password, generated, err := ResolvePassword(dir, "replacement", w)
	if err != nil || generated || password != "replacement" {
		t.Fatalf("explicit password replacement: password=%q generated=%v err=%v", password, generated, err)
	}
}

func TestRandomPasswordsDiffer(t *testing.T) {
	a, _ := randomPassword(generatedLen)
	b, _ := randomPassword(generatedLen)
	if a == b {
		t.Errorf("two random passwords are equal: %q", a)
	}
}
