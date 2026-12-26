package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdoptLanehaul(t *testing.T) {
	r := &rig{T: t, s: newSite(t), dir: t.TempDir()}
	r.reopen()
	t.Cleanup(func() { r.m.Close() })
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r.s.set(func() { r.s.rate = 300_000 })
	id := r.add("/file.bin")
	r.got(id, 1_000_000)
	r.m.Pause(id)
	d := r.wait(id, Paused)
	old := filepath.Join(filepath.Dir(d.Part), ".lanehaul-1.part")
	r.m.Close()
	if err := os.Rename(d.Part, old); err != nil { // what version 1.0 left behind
		t.Fatal(err)
	}
	base := t.TempDir()
	state, _ := os.ReadFile(filepath.Join(r.dir, "home", "state.json"))
	os.MkdirAll(filepath.Join(base, "lanehaul"), 0o700)
	os.WriteFile(filepath.Join(base, "lanehaul", "state.json"), []byte(strings.ReplaceAll(string(state), filepath.Base(d.Part), ".lanehaul-1.part")), 0o600)

	home := filepath.Join(base, "downloop")
	os.MkdirAll(home, 0o700)
	found := OldHome(home)
	if found != filepath.Join(base, "lanehaul") {
		t.Fatal("not found:", found)
	}
	if err := Adopt(found, home); err != nil {
		t.Fatal(err)
	}
	if OldHome(home) != "" || exists(found) {
		t.Error("it would be taken over twice")
	}
	m, err := OpenManager(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.m = m
	if x, _ := m.Get(id); x.Received < 1_000_000 || x.Part != old {
		t.Fatalf("progress is lost: %+v", x)
	}
	r.s.set(func() { r.s.rate = 0 })
	m.Start(id)
	r.good(r.wait(id, Done))
	if exists(old) {
		t.Error("the unfinished file is still there")
	}
	part := filepath.Join(base, ".lanehaul-7.part")
	os.WriteFile(part, nil, 0o600)
	if dropPart(&Download{Part: part}); exists(part) {
		t.Error("an unfinished file of version 1.0 is not deleted with its download")
	}
}
