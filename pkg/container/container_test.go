package container

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeEngine logs its commands and fails the ones listed in fail.
func fakeEngine(t *testing.T, fail ...string) (*Engine, func() string) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$*\" >>" + dir + "/log\ncase \"$1\" in\n"
	for _, f := range fail {
		script += f + ") echo no " + f + " >&2; exit 1;;\n"
	}
	bin := filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte(script+"esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Engine{bin: bin}, func() string {
		b, _ := os.ReadFile(dir + "/log")
		return strings.TrimSpace(string(b))
	}
}

func TestEnsureImage(t *testing.T) {
	const ref = "ghcr.io/the-daonm/bmbox-node@sha256:0123"
	unpublished := DefaultImage()
	defer func() { published = "" }()
	for _, c := range []struct {
		name, published, image string
		fail                   []string
		want                   []string
		err                    bool
	}{
		{name: "present", published: ref, want: []string{"image inspect LOCAL"}},
		{name: "not a release", fail: []string{"image"}, want: []string{"image inspect LOCAL", "build -t LOCAL -"}},
		{name: "release", published: ref, fail: []string{"image"},
			want: []string{"image inspect LOCAL", "pull " + ref, "tag " + ref + " LOCAL"}},
		{name: "registry does not answer", published: ref, fail: []string{"image", "pull"},
			want: []string{"image inspect LOCAL", "pull " + ref, "build -t LOCAL -"}},
		{name: "nothing works", published: ref, fail: []string{"image", "pull", "build"}, err: true,
			want: []string{"image inspect LOCAL", "pull " + ref, "build -t LOCAL -"}},
		{name: "own image", published: ref, image: "example.org/x:1", fail: []string{"image"},
			want: []string{"image inspect example.org/x:1", "pull example.org/x:1"}},
		{name: "own image missing", image: "example.org/x:1", fail: []string{"image", "pull"}, err: true,
			want: []string{"image inspect example.org/x:1", "pull example.org/x:1"}},
	} {
		published = c.published
		local := DefaultImage()
		if (local != unpublished) != (published != "") {
			t.Errorf("%s: another published image must have another local name: %s", c.name, local)
		}
		image := c.image
		if image == "" {
			image = local
		}
		e, ran := fakeEngine(t, c.fail...)
		var log strings.Builder
		err := e.EnsureImage(context.Background(), image, func(f string, a ...any) { fmt.Fprintf(&log, f+"\n", a...) })
		if (err != nil) != c.err {
			t.Errorf("%s: %v", c.name, err)
		}
		if want := strings.ReplaceAll(strings.Join(c.want, "\n"), "LOCAL", local); ran() != want {
			t.Errorf("%s: ran\n%s\nwant\n%s", c.name, ran(), want)
		}
		if c.name == "registry does not answer" && !strings.Contains(log.String(), "no pull") {
			t.Errorf("%s: the reason is not logged: %s", c.name, log.String())
		}
	}
}
