// Package argtest is the contract every flash programmer has with its caller
// about addresses and image files, run by each plugin's tests on its
// simulator.
package argtest

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/progarg"
)

// Containers are small files that are not raw flash bytes, by format.
func Containers() map[string][]byte {
	pad := strings.Repeat("\x00", 64)
	return map[string][]byte{
		"ELF":        []byte("\x7fELF\x01\x01\x01" + pad),
		"Intel HEX":  []byte(":10010000000102030405060708090A0B0C0D0E0F77\n:00000001FF\n"),
		"S-record":   []byte("S00F000068656C6C6F202020202000003C\nS10B00000001020304050607D8\n"),
		"UF2":        []byte("UF2\n\x57\x51\x5d\x9e" + pad),
		"DfuSe":      []byte("DfuSe\x01" + pad),
		"Zigbee OTA": []byte("\x1e\xf1\xee\x0b\x00\x01" + pad),
		"ZIP":        []byte("PK\x03\x04" + pad),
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
	// Writes is non-zero once the simulated flash was erased or written.
	Writes func() int
	// HEX: the backend takes Intel HEX.
	HEX bool
	// EraseAll calls FlashProgramming.erase for the whole flash with extra
	// arguments; nil when the backend has no such mode.
	EraseAll func(extra map[string]any) error
	// Default: a call without an address has a default address.
	Default bool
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
	args := func(kv ...any) map[string]any {
		m := maps.Clone(p.Args)
		m["path"], m["address"] = img, progarg.Canonical(p.Address)
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
			if kv[i+1] == nil {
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
		if n := p.Writes(); n != 0 {
			t.Fatalf("%s: a refused call erased or wrote flash (%d operations)", what, n)
		}
	}
	for name, b := range Containers() {
		if p.HEX && name == "Intel HEX" {
			refused("Intel HEX with an address", args("path", file("addressed.bin", b)))
			continue
		}
		refused(name+" named .bin", args("path", file("container.bin", b)))
	}
	refused("leading zero", args("address", "0"+fmt.Sprint(p.Address)))
	refused("octal prefix", args("address", "0o100"))
	refused("underscores", args("address", "0x1_0000"))
	refused("leading zero in base", args("address", nil, "base", "0"+fmt.Sprint(p.Address)))
	refused("address and base disagree", args("base", progarg.Canonical(p.Address+0x10000)))
	if !p.Default {
		refused("no address", args("address", nil))
	}
	if p.EraseAll != nil {
		if err := p.EraseAll(map[string]any{"address": progarg.Canonical(p.Address), "length": 4.0}); status.Code(err) != codes.InvalidArgument || p.Writes() != 0 {
			t.Fatalf("a whole-flash erase given a range must be refused: %v", err)
		}
	}
	r, err := p.Program(args("address", nil, "base", progarg.Canonical(p.Address)))
	if err != nil {
		t.Fatalf("base alone: %v", err)
	}
	if p.Writes() == 0 {
		t.Fatal("base alone: nothing was written")
	}
	if a, ok := r["address"]; ok {
		if n, err := progarg.Uint(a, 1<<62); err != nil || n != p.Address {
			t.Errorf("base 0x%x was programmed at %v", p.Address, a)
		}
	}
}
