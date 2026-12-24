// Package argtest is the contract every flash programmer has with its caller
// about addresses and image files, run by each plugin's tests on its
// simulator.
package argtest

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/progarg"
)

// Containers are small, structurally valid files that are not raw flash bytes.
// The DFU file is image with a suffix: it passes any check of its first bytes.
func Containers(image []byte) map[string][]byte {
	pad := func(b string, n int) []byte { return append([]byte(b), make([]byte, n-len(b))...) }
	uf2 := pad("UF2\n\x57\x51\x5d\x9e", 512)
	copy(uf2[508:], "\x30\x6f\xb1\x0a")
	ota := pad("\x1e\xf1\xee\x0b\x00\x01\x38\x00", 64)
	ota[52] = 64
	var zipped, gz bytes.Buffer
	zw := zip.NewWriter(&zipped)
	if w, err := zw.Create("app.bin"); err == nil {
		_, _ = w.Write(image)
	}
	_ = zw.Close()
	gw := gzip.NewWriter(&gz)
	_, _ = gw.Write(image)
	_ = gw.Close()
	dfu := append(bytes.Clone(image), 0xFF, 0xFF, 0xFF, 0xFF, 0x83, 0x04, 0x00, 0x01, 'U', 'F', 'D', 16)
	dfu = binary.LittleEndian.AppendUint32(dfu, ^crc32.ChecksumIEEE(dfu))
	return map[string][]byte{
		"ELF":        pad("\x7fELF\x01\x01\x01", 64),
		"Intel HEX":  []byte(":10010000000102030405060708090A0B0C0D0E0F77\n:00000001FF\n"),
		"S-record":   []byte("S00F000068656C6C6F202020202000003C\nS10B00000001020304050607D8\n"),
		"UF2":        uf2,
		"DFU":        dfu,
		"Zigbee OTA": ota,
		"ZIP":        zipped.Bytes(),
		"gzip":       gz.Bytes(),
	}
}

// Programmer adapts one plugin.
type Programmer struct {
	// Program calls FlashProgramming.program.
	Program func(args map[string]any) (map[string]any, error)
	// Args is everything a valid call needs besides path and address.
	Args map[string]any
	// Image is a valid raw image for Address.
	Image   []byte
	Address uint64
	// Flash is the simulated flash from FlashBase on, erased or not.
	Flash     func() []byte
	FlashBase uint64
	// Writes counts the erase and program operations the simulator saw. It
	// may be nil where the simulator has no counter.
	Writes func() int
	// Restore calls FlashProgramming.restore of a valid backup with extra
	// arguments.
	Restore func(extra map[string]any) (map[string]any, error)
	// HEX: the backend takes Intel HEX.
	HEX bool
	// EraseAll calls FlashProgramming.erase for the whole flash with extra
	// arguments; nil when the backend has no such mode.
	EraseAll func(extra map[string]any) error
	// Default: a call without an address has a default address.
	Default bool
}

// With is base with extra on top, for the closures of a Programmer.
func With(base, extra map[string]any) map[string]any {
	m := maps.Clone(base)
	maps.Copy(m, extra)
	return m
}

// Run checks the contract. It ends with one accepted write.
func Run(t *testing.T, p Programmer) {
	t.Helper()
	dir := t.TempDir()
	file := func(name string, b []byte) string {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	img := file("image.bin", p.Image)
	before, ops := bytes.Clone(p.Flash()), 0
	if p.Writes != nil {
		ops = p.Writes()
	}
	// The simulator is the witness: a call that erased or wrote and then
	// failed is not a refusal.
	untouched := func(what string) {
		t.Helper()
		if !bytes.Equal(p.Flash(), before) {
			t.Fatalf("%s: the flash changed", what)
		}
		if p.Writes != nil && p.Writes() != ops {
			t.Fatalf("%s: %d erase or program operations", what, p.Writes()-ops)
		}
	}
	// drop removes an argument; a nil value stays, as an empty YAML key does.
	type drop struct{}
	args := func(kv ...any) map[string]any {
		m := maps.Clone(p.Args)
		m["path"], m["address"] = img, progarg.Canonical(p.Address)
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
			if kv[i+1] == (drop{}) {
				delete(m, kv[i].(string))
			}
		}
		return m
	}
	refused := func(what string, a map[string]any) {
		t.Helper()
		if _, err := p.Program(a); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: want InvalidArgument, got %v", what, err)
		}
		untouched(what)
	}
	for name, b := range Containers(p.Image) {
		if p.HEX && name == "Intel HEX" {
			refused("Intel HEX with an address", args("path", file("addressed.bin", b)))
			continue
		}
		refused(name+" named .bin", args("path", file("container.bin", b)))
	}
	backup := file("backup.bin", p.Image)
	if err := os.WriteFile(backup+".json", []byte(`{"format":"hwlab-x-flash-backup/1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("a backup as the image", args("path", backup))
	refused("bytes named .hex", args("path", file("image.hex", p.Image)))
	refused("leading zero", args("address", "0"+fmt.Sprint(p.Address)))
	refused("octal prefix", args("address", "0o100"))
	refused("underscores", args("address", "0x1_0000"))
	refused("leading zero in base", args("address", drop{}, "base", "0"+fmt.Sprint(p.Address)))
	refused("address and base disagree", args("base", progarg.Canonical(p.Address+0x10000)))
	refused("base without a value", args("address", drop{}, "base", nil))
	refused("address without a value", args("address", nil))
	for _, k := range []string{"start", "offset", "first_page", "count", "partition"} {
		refused("undeclared "+k, args(k, 1.0))
	}
	if !p.Default {
		refused("no address", args("address", drop{}))
	}
	// A dry run is one, or it is refused.
	dry := func(what string, r map[string]any, err error) {
		t.Helper()
		if err == nil && r["dry_run"] != true || err != nil && status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s with dry_run: %v %v", what, r["dry_run"], err)
		}
		untouched(what + " with dry_run")
	}
	r, err := p.Program(args("dry_run", true))
	dry("program", r, err)
	if p.Restore != nil {
		r, err := p.Restore(map[string]any{"dry_run": true})
		dry("restore", r, err)
		if _, err := p.Restore(map[string]any{"path": "one.bin", "backup": "two.bin"}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("restore with two different backups: %v", err)
		}
		untouched("restore with two different backups")
	}
	if p.EraseAll != nil {
		for k, v := range map[string]any{"address": progarg.Canonical(p.Address), "length": 4.0, "partition": "app", "first_page": 1.0, "count": 1.0} {
			if err := p.EraseAll(map[string]any{k: v}); status.Code(err) != codes.InvalidArgument {
				t.Errorf("a whole-flash erase given %s: %v", k, err)
			}
			untouched("whole-flash erase given " + k)
		}
		_ = p.EraseAll(map[string]any{"dry_run": true}) // done as one, or refused
		untouched("a whole-flash erase with dry_run")
	}
	if _, err = p.Program(args("address", drop{}, "base", progarg.Canonical(p.Address))); err != nil {
		t.Fatalf("base alone: %v", err)
	}
	off := p.Address - p.FlashBase
	if got := p.Flash()[off : off+uint64(len(p.Image))]; !bytes.Equal(got, p.Image) {
		t.Fatalf("base alone: the image is not at 0x%x", p.Address)
	}
	if !bytes.Equal(p.Flash()[:off], before[:off]) {
		t.Fatalf("base alone: the flash below 0x%x changed", p.Address)
	}
}
