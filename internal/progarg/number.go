// Package progarg is the one reading of numbers and image files for every
// programming operation: the core checks and normalises arguments with it and
// each programmer plugin parses with it, so an address or a file cannot mean
// one thing where it is checked and another where it is erased.
package progarg

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
)

// ErrLeadingZero refuses "0100": decimal to one reader, octal to another.
var ErrLeadingZero = errors.New("a leading zero is ambiguous (decimal or octal): write plain decimal or 0x-hex")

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

// LoadAddress is where the bytes of a raw image go: the argument "address",
// or its alias "base" (the CLI's --base). Both may be given only when they
// agree. given is false when neither is.
func LoadAddress(args map[string]any, max uint64) (addr uint64, given bool, err error) {
	for _, k := range []string{"address", "base"} {
		v := args[k]
		if v == nil {
			continue
		}
		n, err := Uint(v, max)
		if err != nil {
			return 0, false, fmt.Errorf("%s: %w", k, err)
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

// Schema fragments of the load address of an image, for every program and
// verify method. LoadRequired goes next to "required" where there is no
// default address.
const (
	LoadProps    = `"address":{},"base":{"description":"alias of address: where a raw image goes; both only when equal"}`
	LoadRequired = `"anyOf":[{"required":["address"]},{"required":["base"]}]`
)

// WholeFlash are the arguments that name a range; an operation over the whole
// flash would ignore them.
var WholeFlash = []string{"address", "base", "length", "partition"}

// Unused refuses arguments op would silently ignore: a caller who names a
// range does not expect everything to be erased.
func Unused(args map[string]any, op string, keys ...string) error {
	for _, k := range keys {
		if args[k] != nil {
			return fmt.Errorf("%s would ignore %s: drop it, or choose the mode that uses it", op, k)
		}
	}
	return nil
}
