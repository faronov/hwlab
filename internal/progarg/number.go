// Package progarg is the one reading of numbers and image files for every
// programming operation: the core checks and normalises arguments with it and
// each programmer plugin parses with it, so an address or a file cannot mean
// one thing where it is checked and another where it is erased.
package progarg

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// ErrLeadingZero refuses "0100": decimal to one reader, octal to another.
var ErrLeadingZero = errors.New("a leading zero is ambiguous (decimal or octal): write plain decimal or 0x-hex")

// AddressKeys name arguments that carry target addresses or sizes. They may be
// given as a hex/decimal string (full 64-bit range) or as an integer below
// 2^53.
var AddressKeys = map[string]bool{
	"address": true, "addr": true, "base": true, "start": true, "end": true,
	"offset": true, "length": true, "size": true, "count": true,
}

// maxExact is the first integer a JSON number may no longer hold exactly.
const maxExact = 1 << 53

// ParseUint reads an unsigned number: decimal, or hex with 0x. Nothing else
// is accepted: no octal or leading zero, no 0b/0o, no sign, no underscores.
func ParseUint(s string) (uint64, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, errors.New("empty number")
	}
	if strings.HasPrefix(t, "0x") || strings.HasPrefix(t, "0X") {
		n, err := strconv.ParseUint(t[2:], 16, 64)
		if err != nil {
			return 0, fmt.Errorf("%q is not a 0x-hex number below 2^64", s)
		}
		return n, nil
	}
	if AmbiguousZero(t) {
		return 0, fmt.Errorf("%q: %w", s, ErrLeadingZero)
	}
	n, err := strconv.ParseUint(t, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a decimal or 0x-hex number below 2^64", s)
	}
	return n, nil
}

// AmbiguousZero reports an integer literal that starts with a zero which is
// not 0x: YAML and Go read "0100" as 64, a person reads 100.
func AmbiguousZero(s string) bool {
	t := strings.TrimLeft(strings.TrimSpace(s), "+-")
	if len(t) < 2 || t[0] != '0' {
		return false
	}
	if t[1] == 'o' || t[1] == 'O' || t[1] == 'b' || t[1] == 'B' {
		t = "0" + t[2:]
	}
	for _, c := range t {
		if (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// Canonical is the one spelling every reader agrees on.
func Canonical(n uint64) string { return "0x" + strconv.FormatUint(n, 16) }

// Uint reads an argument value, a number or a ParseUint string, of at most max.
func Uint(v any, max uint64) (uint64, error) {
	var n uint64
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || x < 0 || x != math.Trunc(x) || x >= maxExact {
			return 0, fmt.Errorf("%v is not a non-negative integer", x)
		}
		n = uint64(x)
	case string:
		var err error
		if n, err = ParseUint(x); err != nil {
			return 0, err
		}
	case int, int8, int16, int32, int64:
		i := reflect.ValueOf(x).Int()
		if i < 0 {
			return 0, fmt.Errorf("%v is not a non-negative integer", x)
		}
		n = uint64(i)
	case uint, uint8, uint16, uint32, uint64:
		n = reflect.ValueOf(x).Uint()
	default:
		return 0, errors.New(`want a number or a string like "0x20000000"`)
	}
	if n > max {
		return 0, fmt.Errorf("0x%x is above the limit 0x%x", n, max)
	}
	return n, nil
}

// Addr32 is Uint for a 32-bit address.
func Addr32(v any) (uint32, error) {
	n, err := Uint(v, math.MaxUint32)
	return uint32(n), err
}

// OptUint reads an optional integer argument of at most max. An argument that
// is there without a value (an empty YAML key, JSON null) is an error: whoever
// names it means something by it.
func OptUint(args map[string]any, key string, max uint64) (n uint64, given bool, err error) {
	v, ok := args[key]
	if !ok {
		return 0, false, nil
	}
	if v == nil {
		return 0, false, fmt.Errorf("%s is given without a value", key)
	}
	if n, err = Uint(v, max); err != nil {
		return 0, false, fmt.Errorf("%s: %w", key, err)
	}
	return n, true, nil
}

// OptLength is OptUint for a number of bytes: at least one.
func OptLength(args map[string]any, max int) (n int, given bool, err error) {
	u, given, err := OptUint(args, "length", uint64(max))
	if err == nil && given && u == 0 {
		err = fmt.Errorf("length: want 1..%d", max)
	}
	return int(u), given, err
}

// NeedLength is OptLength for a method without a default length.
func NeedLength(args map[string]any, max int) (int, error) {
	n, given, err := OptLength(args, max)
	if err == nil && !given {
		err = fmt.Errorf("length is required: 1..%d bytes", max)
	}
	return n, err
}

// LoadAddress is where the bytes of a raw image go: the argument "address",
// or its alias "base" (the CLI's --base). Both may be given only when they
// agree. given is false when neither is.
func LoadAddress(args map[string]any, max uint64) (addr uint64, given bool, err error) {
	for _, k := range []string{"address", "base"} {
		n, ok, err := OptUint(args, k, max)
		if err != nil {
			return 0, false, err
		}
		if !ok {
			continue
		}
		if given && n != addr {
			return 0, false, fmt.Errorf("address 0x%x and base 0x%x disagree: both are the load address of the image, give one", addr, n)
		}
		addr, given = n, true
	}
	return addr, given, nil
}

// LoadAddress32 is LoadAddress for a target with 32-bit addresses.
func LoadAddress32(args map[string]any) (uint32, bool, error) {
	n, given, err := LoadAddress(args, math.MaxUint32)
	return uint32(n), given, err
}

// NeedLoadAddress32 is LoadAddress32 for a method without a default address.
func NeedLoadAddress32(args map[string]any) (uint32, error) {
	n, given, err := LoadAddress32(args)
	if err == nil && !given {
		err = errors.New("address (or its alias base) is required: where the image goes")
	}
	return n, err
}

// Schema fragments of an image's load address and of the raw override, for
// every program and verify method. LoadRequired goes next to "required" where there is no
// default address.
const (
	LoadProps    = `"address":{},"base":{"description":"alias of address: where a raw image goes; both only when equal"},"raw":{"type":"boolean","description":"write or compare the file as it is, even when its content looks like a container (HEX, ELF, ZIP, ...) or is no bootable image"}`
	LoadRequired = `"anyOf":[{"required":["address"]},{"required":["base"]}]`
)

// WholeFlash are the arguments that name a part of the flash; an operation
// over all of it would ignore them.
var WholeFlash = []string{"address", "addr", "base", "offset", "start", "end", "length", "size", "partition", "pages", "first_page", "count"}

// Unused refuses arguments op would silently ignore: a caller who names a
// range does not expect everything to be erased.
func Unused(args map[string]any, op string, keys ...string) error {
	for _, k := range keys {
		if _, given := args[k]; given {
			return fmt.Errorf("%s would ignore %s: drop it, or choose the mode that uses it", op, k)
		}
	}
	return nil
}

// decisive arguments say what is touched and whether anything is: a method
// that does not know one of them must not run as if it had not been given.
var decisive = append([]string{"dry_run", "path", "mode", "verify"}, WholeFlash...)

// CheckDeclared refuses decisive arguments the method's JSON schema does not
// declare. The core calls it for every call and each programmer again for
// itself. dry_run counts for every method, the others for flash programming.
func CheckDeclared(capability, method, schema string, args map[string]any) error {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	known := json.Unmarshal([]byte(schema), &s) == nil
	for _, k := range decisive {
		_, declared := s.Properties[k]
		_, given := args[k]
		judged := k == "dry_run" || known && capability == "FlashProgramming"
		if given && judged && !declared {
			return fmt.Errorf("%s.%s does not take %s: it would be ignored, so nothing was done", capability, method, k)
		}
	}
	return nil
}

// IsBackup reports a file with the manifest of an hwlab backup next to it.
func IsBackup(path string) bool {
	b, err := os.ReadFile(path + ".json")
	if path == "" || err != nil {
		return false
	}
	var m struct {
		Format string `json:"format"`
	}
	return json.Unmarshal(b, &m) == nil && strings.HasPrefix(m.Format, "hwlab-") && strings.Contains(m.Format, "-flash-backup/")
}

// notABackup refuses a backup as an image: program does not ask which chip it
// is of, restore does.
func notABackup(path any) error {
	p, _ := path.(string)
	if !IsBackup(p) {
		return nil
	}
	return fmt.Errorf("%s is a backup (its manifest is next to it) and program does not check which chip it is of: use FlashProgramming.restore", p)
}

// CheckCall is CheckDeclared with the schema looked up in a plugin's methods.
// It also refuses a backup as the image of a program call.
func CheckCall(methods []*pluginv1.MethodSpec, capability, method string, args map[string]any) error {
	// The PHY62xx loader of the J-Link plugin has no restore and judges a
	// backup itself.
	if capability == "FlashProgramming" && method == "program" && args["flash_loader"] == nil {
		if err := notABackup(args["path"]); err != nil {
			return err
		}
	}
	for _, m := range methods {
		if m.GetCapability() == capability && m.GetName() == method {
			return CheckDeclared(capability, method, m.GetArgsSchemaJson(), args)
		}
	}
	return nil
}

// BackupPath is the backup of a restore: backup, or its alias path (the CLI's
// --path). Two different files are an error.
func BackupPath(args map[string]any) (string, error) {
	var out string
	for _, k := range []string{"backup", "path"} {
		v, given := args[k]
		if !given {
			continue
		}
		s, ok := v.(string)
		if !ok || s == "" {
			return "", fmt.Errorf("%s: want the path of a backup .bin", k)
		}
		if out != "" && out != s {
			return "", fmt.Errorf("backup %s and path %s are two different files: both name the backup to restore, give one", out, s)
		}
		out = s
	}
	return out, nil
}
