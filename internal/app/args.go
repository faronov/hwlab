package app

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/progarg"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// maxExactInt is the largest integer a JSON number (float64) holds exactly.
const maxExactInt = 1 << 53

// maxStringArg bounds a single string argument; bulk data goes through a file
// in the artifacts directory instead.
const maxStringArg = 2 << 20

// addressKeys name arguments that carry target addresses or sizes. They may
// be given as a hex/decimal string (full 64-bit range) or as an integer below
// 2^53.
var addressKeys = map[string]bool{
	"address": true, "addr": true, "base": true, "start": true, "end": true,
	"offset": true, "length": true, "size": true, "count": true,
}

// fileKeys name arguments that are host file or directory paths.
var fileKeys = map[string]bool{"path": true, "backup": true, "backup_path": true, "dir": true, "file": true}

// placementKeys are the arguments that say where in flash or which image
// file; a FlashProgramming method that does not declare one of them would
// ignore it, so giving it is an error.
var placementKeys = map[string]bool{
	"address": true, "addr": true, "base": true, "offset": true, "length": true, "size": true,
	"path": true, "mode": true, "verify": true,
}

// ParseUint64 parses "0x.." hex or plain decimal; nothing else (no octal, no
// leading zero, no underscores, no sign) so an address means one thing
// everywhere. Plugins parse with the same function.
func ParseUint64(s string) (uint64, error) { return progarg.ParseUint(s) }

// ValidateArgs rejects malformed numbers and addresses before anything is
// sent to a plugin: NaN/Inf, integers that a JSON number cannot hold exactly,
// negative or fractional addresses, unparsable address strings, address+length
// overflowing 64 bits and oversized strings.
func ValidateArgs(args map[string]any) error {
	return validateArgs(args, nil)
}

// ValidateArgsWithSchema is ValidateArgs, except that a top-level property
// typed "number" and explicitly marked "x-hwlab-number": true is read as a
// free number, not an address. Only marked properties are exempt: a timebase
// or channel offset may be fractional, while addresses and sizes (length,
// count, start, end, ...) keep the address rules even when a schema types
// them as numbers.
func ValidateArgsWithSchema(schema string, args map[string]any) error {
	return validateArgs(args, schemaNumberKeys(schema))
}

func validateArgs(args map[string]any, numeric map[string]bool) error {
	if err := rejectCoreArgs(args); err != nil {
		return err
	}
	if err := walkArgs("args", args, numeric); err != nil {
		return err
	}
	a, aok := addrValue(args, "address", "addr")
	l, lok := addrValue(args, "length", "size")
	if aok && lok && l > 0 && a+l-1 < a {
		return apperr.Newf(apperr.BadAddress, "args: address 0x%x + length 0x%x overflows the 64-bit address space", a, l)
	}
	return nil
}

// rejectCoreArgs refuses the argument names reserved for the core
// (pluginv1.ArgCorePrefix): plugins trust them.
func rejectCoreArgs(args map[string]any) error {
	for k := range args {
		if strings.HasPrefix(k, pluginv1.ArgCorePrefix) {
			return apperr.Newf(apperr.InvalidArgument, "args: %q is reserved for the core", k)
		}
	}
	return nil
}

// schemaNumberKeys returns the top-level properties a schema marks as free
// numbers: type "number" plus "x-hwlab-number": true. Without the marker a
// number-typed property that happens to be named like an address or size keeps
// the core address checks.
func schemaNumberKeys(schema string) map[string]bool {
	var props struct {
		Properties map[string]struct {
			Type   any  `json:"type"`
			Number bool `json:"x-hwlab-number"`
		} `json:"properties"`
	}
	if strings.TrimSpace(schema) == "" || json.Unmarshal([]byte(schema), &props) != nil {
		return nil
	}
	out := map[string]bool{}
	for k, p := range props.Properties {
		if p.Type == "number" && p.Number {
			out[k] = true
		}
	}
	return out
}

func addrValue(args map[string]any, keys ...string) (uint64, bool) {
	for _, k := range keys {
		switch v := args[k].(type) {
		case string:
			if n, err := ParseUint64(v); err == nil {
				return n, true
			}
		case float64:
			if v >= 0 && v == math.Trunc(v) && v < maxExactInt {
				return uint64(v), true
			}
		case int, int8, int16, int32, int64:
			if n := reflect.ValueOf(v).Int(); n >= 0 {
				return uint64(n), true
			}
		case uint, uint8, uint16, uint32, uint64:
			return reflect.ValueOf(v).Uint(), true
		}
	}
	return 0, false
}

func walkArgs(path string, v any, numeric map[string]bool) error {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p := path + "." + k
			// Only top-level arguments can be re-typed by the schema; a
			// nested "offset" is still an address.
			if addressKeys[k] && (path != "args" || !numeric[k]) {
				if err := checkAddress(p, x[k]); err != nil {
					return err
				}
				continue
			}
			if err := walkArgs(p, x[k], numeric); err != nil {
				return err
			}
		}
	case []any:
		for i, e := range x {
			if err := walkArgs(fmt.Sprintf("%s[%d]", path, i), e, numeric); err != nil {
				return err
			}
		}
	case float64:
		return checkNumber(path, x)
	case string:
		if len(x) > maxStringArg {
			return apperr.Newf(apperr.InvalidArgument, "%s: string of %d bytes exceeds %d; pass bulk data as a file in the artifacts directory", path, len(x), maxStringArg)
		}
	}
	return nil
}

// canonicalAddresses rewrites every address and size given as text to the one
// spelling (lower-case 0x-hex) that no reader can take for another number.
func canonicalAddresses(v any, numeric map[string]bool, top bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if s, ok := e.(string); ok && addressKeys[k] && (!top || !numeric[k]) {
				if n, err := ParseUint64(s); err == nil {
					x[k] = progarg.Canonical(n)
				}
				continue
			}
			canonicalAddresses(e, numeric, false)
		}
	case []any:
		for _, e := range x {
			canonicalAddresses(e, numeric, false)
		}
	}
}

// refuseIgnored refuses a placement argument that a FlashProgramming method
// does not declare: silently dropping --base would program the start of flash.
func refuseIgnored(capability, method, schema string, args map[string]any) error {
	if capability != pluginv1.CapFlashProgramming {
		return nil
	}
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal([]byte(schema), &s) != nil || s.Properties == nil {
		return nil
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		if _, declared := s.Properties[k]; placementKeys[k] && !declared && args[k] != nil {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	return apperr.Newf(apperr.InvalidArgument, "%s.%s does not take %s: it would be ignored, so nothing was done", capability, method, strings.Join(keys, ", "))
}

func checkNumber(path string, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return apperr.Newf(apperr.InvalidArgument, "%s: not a finite number", path)
	}
	if f == math.Trunc(f) && math.Abs(f) >= maxExactInt {
		return apperr.Newf(apperr.InvalidArgument, "%s: %v cannot be represented exactly in JSON; pass large integers as a hex string such as \"0x...\"", path, f)
	}
	return nil
}

func checkAddress(path string, v any) error {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		if _, err := ParseUint64(x); err != nil {
			return apperr.Newf(apperr.InvalidArgument, "%s: want a 0x-hex or decimal unsigned number below 2^64: %v", path, err)
		}
	case float64:
		if err := checkNumber(path, x); err != nil {
			return err
		}
		if x < 0 || x != math.Trunc(x) {
			return apperr.Newf(apperr.InvalidArgument, "%s: %v is not a non-negative integer", path, x)
		}
	case int, int8, int16, int32, int64:
		if reflect.ValueOf(x).Int() < 0 {
			return apperr.Newf(apperr.InvalidArgument, "%s: %v is not a non-negative integer", path, x)
		}
	case uint, uint8, uint16, uint32, uint64:
		// Go-native integers (from YAML or in-process callers) are exact.
	default:
		return apperr.Newf(apperr.InvalidArgument, "%s: want a hex/decimal string or an integer", path)
	}
	return nil
}

// validateSchema checks args against the method's declared JSON schema. A
// schema that cannot be compiled is ignored: the plugin still validates.
func validateSchema(schema string, args map[string]any) error {
	if strings.TrimSpace(schema) == "" {
		return nil
	}
	var s jsonschema.Schema
	if err := json.Unmarshal([]byte(schema), &s); err != nil {
		return nil
	}
	rs, err := s.Resolve(nil)
	if err != nil {
		return nil
	}
	in := args
	if in == nil {
		in = map[string]any{}
	}
	if err := rs.Validate(in); err != nil {
		return apperr.Newf(apperr.InvalidArgument, "args do not match the method schema: %s", firstLine(err.Error()))
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// ArtifactsRoot is the only host directory file arguments may point into
// when a request is file-confined (MCP).
func (a *App) ArtifactsRoot() string { return filepath.Join(a.Cfg.Home, "artifacts") }

// confineFiles returns a copy of args whose file/dir arguments are resolved
// inside ArtifactsRoot: relative paths land under artifacts/mcp, absolute
// ones must already be inside; ".." escapes and symlink escapes are refused.
func (a *App) confineFiles(args map[string]any) (map[string]any, error) {
	if len(args) == 0 {
		return args, nil
	}
	root, err := filepath.Abs(a.ArtifactsRoot())
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		out[k] = v
		s, ok := v.(string)
		if !ok || !fileKeys[k] || s == "" {
			continue
		}
		p := s
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, "mcp", p)
		}
		p = filepath.Clean(p)
		if !within(root, p) && !within(realRoot, p) {
			return nil, apperr.Newf(apperr.PathDenied, "args.%s: %q is outside the hwlab artifacts directory %s: over MCP, "+
				"file arguments must be inside it (a relative path resolves under %s); copy the file there first", k, s, root, filepath.Join(root, "mcp"))
		}
		// Resolve symlinks of the deepest existing ancestor.
		real, err := evalExisting(p)
		if err != nil || !within(realRoot, real) {
			return nil, apperr.Newf(apperr.PathDenied, "args.%s: %q resolves outside the hwlab artifacts directory %s "+
				"(a symlink or .. leads out of it): copy the file into the directory instead of linking it", k, s, root)
		}
		if k != "dir" {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return nil, err
			}
		}
		out[k] = p
	}
	return out, nil
}

// stepFiles prepares the file arguments of an experiment step before the
// run starts. Confined (MCP), they are resolved inside the artifacts
// directory exactly like invoke and target_op arguments (missing parent
// directories are created there). Otherwise (CLI) a path keeps its meaning
// (relative to the working directory) and a missing parent directory is
// created when it lies inside the working directory or the artifacts
// directory, with mode 0700; anything else, including a path that leaves
// those through ".." or a symlink, is refused when its parent is missing,
// before any device is touched.
func (a *App) stepFiles(args map[string]any, confine bool) (map[string]any, error) {
	if confine {
		return a.confineFiles(args)
	}
	var roots []string
	if r, err := filepath.Abs(a.ArtifactsRoot()); err == nil {
		roots = append(roots, r)
	}
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, wd)
	}
	for k, v := range args {
		s, ok := v.(string)
		if !ok || !fileKeys[k] || k == "dir" || s == "" {
			continue
		}
		abs, err := filepath.Abs(s)
		if err != nil {
			return nil, apperr.Newf(apperr.InvalidArgument, "args.%s: %v", k, err)
		}
		parent := filepath.Dir(abs)
		if st, err := os.Stat(parent); err == nil && st.IsDir() {
			continue
		}
		real, err := evalExisting(parent)
		if err != nil {
			return nil, apperr.Newf(apperr.PathDenied, "args.%s: %q: no existing ancestor directory", k, s)
		}
		inside := false
		for _, r := range roots {
			rr, err := evalExisting(r)
			if err != nil {
				rr = r
			}
			inside = inside || (within(r, parent) && within(rr, real))
		}
		if !inside {
			return nil, apperr.Newf(apperr.PathDenied, "args.%s: the directory %s does not exist and is outside the directories hwlab creates "+
				"(the working directory and %s); create it first", k, parent, a.ArtifactsRoot())
		}
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return nil, fmt.Errorf("args.%s: create %s: %w", k, parent, err)
		}
	}
	return args, nil
}

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func evalExisting(p string) (string, error) {
	cur, rest := p, ""
	for {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", os.ErrNotExist
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// CLIText is a command-line argument value: the text as typed and its
// scalar reading (a number, boolean or string, as YAML reads it). A front end
// that only has text puts CLIText in the arguments; prepareArgs passes the
// text when the method's schema declares the argument a string and the
// scalar otherwise. So "data=12345678" or "data=0x00ff" stays the hex string
// it was typed as, while "length=64" is a number.
type CLIText struct {
	Text  string
	Value any
}

// ResolveCLIText replaces every CLIText in args by its text when the
// top-level property of the JSON schema has type "string" (only string), and
// by its scalar reading otherwise (no schema, no such property, an untyped
// property or a non-string type). An address or size is read from the text
// by ParseUint64, never by YAML, which takes "0100" for octal.
func ResolveCLIText(schema string, args map[string]any) {
	var props struct {
		Properties map[string]struct {
			Type any `json:"type"`
		} `json:"properties"`
	}
	if strings.TrimSpace(schema) != "" {
		_ = json.Unmarshal([]byte(schema), &props)
	}
	numeric := schemaNumberKeys(schema)
	for k, v := range args {
		t, ok := v.(CLIText)
		if !ok {
			continue
		}
		args[k] = t.Value
		if p, ok := props.Properties[k]; ok && p.Type == "string" {
			args[k] = t.Text
			continue
		}
		if addressKeys[k] && !numeric[k] {
			args[k] = t.Text
			if n, err := ParseUint64(t.Text); err == nil && n < maxExactInt {
				args[k] = float64(n)
			}
		}
	}
}

// prepareArgs confines file arguments (when asked), validates numbers and
// addresses, checks the method's declared schema, and leaves the addresses in
// canonical form for the plugin.
func (a *App) prepareArgs(spec interface {
	GetArgsSchemaJson() string
	GetCapability() string
	GetName() string
}, args *map[string]any, confine bool) error {
	ResolveCLIText(spec.GetArgsSchemaJson(), *args)
	if confine {
		c, err := a.confineFiles(*args)
		if err != nil {
			return err
		}
		*args = c
	}
	if err := ValidateArgsWithSchema(spec.GetArgsSchemaJson(), *args); err != nil {
		return err
	}
	if err := refuseIgnored(spec.GetCapability(), spec.GetName(), spec.GetArgsSchemaJson(), *args); err != nil {
		return err
	}
	if err := validateSchema(spec.GetArgsSchemaJson(), *args); err != nil {
		return err
	}
	canonicalAddresses(*args, schemaNumberKeys(spec.GetArgsSchemaJson()), true)
	return nil
}

// CheckExperimentPath restricts experiment files read over MCP to YAML files
// below the hwlab home or the server's working directory.
func (a *App) CheckExperimentPath(p string) (string, error) {
	ext := strings.ToLower(filepath.Ext(p))
	if ext != ".yaml" && ext != ".yml" {
		return "", apperr.Newf(apperr.PathDenied, "experiment path %q: only .yaml/.yml files may be loaded", p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", apperr.Newf(apperr.NotFound, "experiment file %q not found", p)
	}
	roots := []string{a.Cfg.Home}
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, wd)
	}
	for _, r := range roots {
		if rr, err := filepath.EvalSymlinks(r); err == nil && within(rr, real) {
			return real, nil
		}
	}
	return "", apperr.Newf(apperr.PathDenied, "experiment path %q is outside the hwlab home and the working directory", p)
}
