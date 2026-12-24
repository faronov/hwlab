// Package clonetest is the contract of restoring a backup, checked against
// each programmer that can put it into another chip: which chip a backup may
// go to is decided the same way everywhere.
package clonetest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/flashbackup"
)

// Plugin adapts one programmer on its simulator.
type Plugin struct {
	// Backup takes a backup into dir and returns its .bin.
	Backup func(dir string) (string, error)
	// Restore restores with extra arguments; Program changes a few bytes with
	// the given backup.
	Restore func(path string, extra map[string]any) (map[string]any, error)
	Program func(backup string) error
	// Flash is the simulated flash; Flip changes one byte of it.
	Flash func() []byte
	Flip  func(off int)
	// ID sets the last byte of the unique id; Blank makes all of it read as
	// ones.
	ID    func(last byte)
	Blank func()
	// Unreadable makes the id register fail (nil: the simulator cannot).
	Unreadable func(on bool)
	// Corrupt makes programming write wrong bytes.
	Corrupt func(on bool)
}

// Run checks the contract.
func Run(t *testing.T, p Plugin) {
	t.Helper()
	t.Setenv("HWLAB_HOME", t.TempDir())
	backup := func() string {
		t.Helper()
		b, err := p.Backup(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	refused := func(what, why string, err error, before []byte) {
		t.Helper()
		if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), why) {
			t.Fatalf("%s: want FailedPrecondition %q, got %v", what, why, err)
		}
		if !bytes.Equal(p.Flash(), before) {
			t.Fatalf("%s changed the flash", what)
		}
	}
	yes := map[string]any{"confirm_clone": flashbackup.CloneToken}
	p.ID(1)
	donor := backup()
	want := bytes.Clone(p.Flash())
	if r, err := p.Restore(donor, nil); err != nil || r["cloned"] != nil {
		t.Fatalf("restore into the same chip: %v %v", r, err)
	}

	p.ID(2)
	// The contents are equal, so only the identity tells the boards apart.
	refused("a change with the backup of another chip", "another chip", p.Program(donor), want)
	p.Flip(len(want) / 2)
	mine := bytes.Clone(p.Flash())
	_, err := p.Restore(donor, nil)
	refused("restore into another chip", "network keys and counters are cloned", err, mine)
	_, err = p.Restore(donor, map[string]any{"confirm_clone": "yes"})
	refused("restore with a wrong token", "another chip", err, mine)
	_, err = p.Restore(family(t, donor), yes)
	refused("restore of a backup of another family", "another chip type", err, mine)
	if p.Unreadable != nil {
		p.Unreadable(true)
		_, berr := p.Backup(t.TempDir())
		_, rerr := p.Restore(donor, yes)
		for what, err := range map[string]error{"backup": berr, "restore": rerr, "program": p.Program(donor)} {
			if err == nil || !bytes.Equal(p.Flash(), mine) {
				t.Fatalf("%s with an id register that does not answer: %v", what, err)
			}
		}
		p.Unreadable(false)
	}

	// A clone saves the connected chip first, and says where in an error.
	p.Corrupt(true)
	if _, err = p.Restore(donor, yes); err == nil || !strings.Contains(err.Error(), "What the chip held before is in ") {
		t.Fatalf("a failed clone does not name the backup: %v", err)
	}
	p.Corrupt(false)
	_, own, _ := strings.Cut(err.Error(), "What the chip held before is in ")
	if _, err := p.Restore(strings.Fields(own)[0], nil); err != nil || !bytes.Equal(p.Flash(), mine) {
		t.Fatalf("the way back after a failed clone: %v", err)
	}
	r, err := p.Restore(donor, yes)
	if err != nil || r["cloned"] != true || !bytes.Equal(p.Flash(), want) {
		t.Fatalf("a confirmed clone: %v %v", r, err)
	}
	if _, err = p.Restore(r["receiver_backup"].(string), nil); err != nil || !bytes.Equal(p.Flash(), mine) {
		t.Fatalf("the way back after a clone: %v", err)
	}

	// A backup of an earlier version is readable and may be of any board.
	old := legacy(t, r["receiver_backup"].(string))
	if err := p.Program(old); err != nil {
		t.Fatalf("a backup of an earlier version as backup=: %v", err)
	}
	now := bytes.Clone(p.Flash())
	_, err = p.Restore(old, nil)
	refused("restore of a backup that names no chip", "does not say which chip", err, now)
	if _, err = p.Restore(old, yes); err != nil || !bytes.Equal(p.Flash(), mine) {
		t.Fatalf("a confirmed restore of an old backup: %v", err)
	}

	// All ones is no id: every blank chip would be the same one.
	p.Blank()
	anon := backup()
	_, err = p.Restore(anon, nil)
	refused("restore into a chip without an id", "does not say which chip", err, mine)
	if _, err = p.Restore(anon, yes); err != nil {
		t.Fatal(err)
	}
}

// RunOwnOnly checks a programmer that restores only a chip's own backup. Its
// session may outlive the chip: Plugin.ID and Blank change the chip without
// telling it, reopen starts a new session. Unreadable and Corrupt are not used.
func RunOwnOnly(t *testing.T, p Plugin, reopen func()) {
	t.Helper()
	yes := map[string]any{"confirm_clone": flashbackup.CloneToken}
	backup := func() string {
		t.Helper()
		b, err := p.Backup(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	p.ID(1)
	reopen()
	donor := backup()
	want := bytes.Clone(p.Flash())
	p.ID(2)
	for _, session := range []string{"the old session", "a new session"} {
		for what, call := range map[string]func() error{
			"program": func() error { return p.Program(donor) },
			"restore": func() error { _, err := p.Restore(donor, yes); return err },
		} {
			if err := call(); status.Code(err) != codes.FailedPrecondition || !bytes.Equal(p.Flash(), want) {
				t.Fatalf("%s of another chip in %s: %v", what, session, err)
			}
		}
		reopen()
	}
	// A blank factory address is no identity, and its owner still gets back.
	p.Blank()
	reopen()
	anon := backup()
	if err := p.Program(anon); err != nil {
		t.Fatalf("a backup that equals the flash: %v", err)
	}
	now := bytes.Clone(p.Flash())
	if bytes.Equal(now, want) {
		t.Fatal("the program changed nothing")
	}
	if _, err := p.Restore(anon, nil); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "does not say which chip") || !bytes.Equal(p.Flash(), now) {
		t.Fatalf("restore into a chip without an address: %v", err)
	}
	r, err := p.Restore(anon, yes)
	if err != nil || !bytes.Equal(p.Flash(), want) {
		t.Fatalf("%v %v", r, err)
	}
	if b, err := os.ReadFile(r["receiver_backup"].(string)); err != nil || !bytes.Equal(b, now) {
		t.Fatalf("the backup before the restore: %v", err)
	}
}

// legacy copies a backup without what the shared store adds.
func legacy(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mb, _ := os.ReadFile(path + ".json")
	var doc map[string]any
	if err := json.Unmarshal(mb, &doc); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"identity", "regions", "key"} {
		delete(doc, k)
	}
	mb, _ = json.Marshal(doc)
	out := t.TempDir() + "/old.bin"
	if err := os.WriteFile(out, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out+".json", mb, 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

// family is the same backup from a chip of another family.
func family(t *testing.T, path string) string {
	t.Helper()
	var doc map[string]any
	data, m, err := flashbackup.Load(path, &doc)
	if err != nil {
		t.Fatal(err)
	}
	c, sum := *m.Chip, sha256.Sum256(data[""])
	c.Kind = "another family"
	out, _, err := flashbackup.Set{Prefix: "x", Chip: c, Regions: []flashbackup.Region{{Name: "flash", Data: data[""], SecondRead: hex.EncodeToString(sum[:])}}}.Publish(t.TempDir(), &doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// With is base with extra on top.
func With(base, extra map[string]any) map[string]any {
	m := maps.Clone(base)
	maps.Copy(m, extra)
	return m
}
