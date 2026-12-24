package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/adiv5"
	"github.com/faronov/hwlab/internal/apperr"
	"github.com/faronov/hwlab/internal/config"
	"github.com/faronov/hwlab/internal/cortexm"
	"github.com/faronov/hwlab/internal/policy"
	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	scpiplugin "github.com/faronov/hwlab/plugins/scpi"
)

func internalApp(t *testing.T) *App {
	t.Helper()
	cfg := config.Config{Home: t.TempDir()}
	cfg.SessionsDir = filepath.Join(cfg.Home, "sessions")
	a := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { a.Close(context.Background()) })
	return a
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"apperr", apperr.Newf(apperr.PathDenied, "x"), apperr.PathDenied},
		{"wrapped-apperr", fmt.Errorf("ctx: %w", apperr.Newf(apperr.BadAddress, "x")), apperr.BadAddress},
		{"cancel", context.Canceled, apperr.Cancelled},
		{"deadline", context.DeadlineExceeded, apperr.Timeout},
		{"usb-timeout", usb.ErrTimeout, apperr.Timeout},
		{"usb-gone", fmt.Errorf("read: %w", usb.ErrDisconnected), apperr.DeviceGone},
		{"usb-busy", usb.ErrBusy, apperr.Busy},
		{"usb-perm", usb.ErrPermission, apperr.PermissionDenied},
		{"swd-noack", adiv5.ErrNoACK, apperr.SWDNoACK},
		{"swd-wait", adiv5.ErrWait, apperr.SWDWait},
		{"swd-fault", adiv5.ErrFault, apperr.SWDFault},
		{"swd-proto", adiv5.ErrProtocol, apperr.SWDProtocol},
		{"not-halted", cortexm.ErrNotHalted, apperr.TargetNotHalted},
		{"verify", cortexm.ErrVerify, apperr.VerifyFailed},
		{"grpc-gone", status.Error(codes.Unavailable, "DEVICE_GONE: unplugged"), apperr.DeviceGone},
		{"grpc-busy", status.Error(codes.FailedPrecondition, "BUSY: owned"), apperr.Busy},
		{"grpc-usb-busy", status.Error(codes.FailedPrecondition, "stlink open device: "+usb.ErrBusy.Error()+": interface 0 is claimed"), apperr.Busy},
		{"grpc-usb-gone", status.Error(codes.Unknown, "read: "+usb.ErrDisconnected.Error()), apperr.DeviceGone},
		{"grpc-unsupported-hw", status.Error(codes.FailedPrecondition, "UNSUPPORTED_BY_ATTACHED_HW: no target"), apperr.UnsupportedByAttachedHW},
		{"grpc-protected", status.Error(codes.PermissionDenied, "flash is read protected"), apperr.ProtectedTarget},
		{"grpc-perm", status.Error(codes.PermissionDenied, "allow_flash not set"), apperr.PermissionDenied},
		{"grpc-invalid", status.Error(codes.InvalidArgument, "bad"), apperr.InvalidArgument},
		{"grpc-range", status.Error(codes.OutOfRange, "bad"), apperr.BadAddress},
		{"grpc-notfound", status.Error(codes.NotFound, "x"), apperr.NotFound},
		{"grpc-unimpl", status.Error(codes.Unimplemented, "x"), apperr.Unsupported},
		{"grpc-precondition", status.Error(codes.FailedPrecondition, "backup /x: no such file"), apperr.PreconditionFailed},
		{"grpc-dataloss", status.Error(codes.DataLoss, "x"), apperr.VerifyFailed},
		{"text-only-swd", status.Error(codes.Unknown, "dp read: "+adiv5.ErrNoACK.Error()), apperr.SWDNoACK},
		{"plain", errors.New("boom"), apperr.Internal},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Classify(c.err)
			if got.Code != c.want {
				t.Fatalf("code %s, want %s (%+v)", got.Code, c.want, got)
			}
			if got.Message == "" {
				t.Error("empty message")
			}
			if strings.Contains(got.Message, "rpc error:") {
				t.Errorf("transport prefix leaked: %q", got.Message)
			}
			if _, ok := ErrorCodes[got.Code]; !ok {
				t.Errorf("code %s missing from ErrorCodes", got.Code)
			}
		})
	}
	if c := Classify(&policy.ConfirmationRequired{}); c.Code != apperr.ConfirmationRequired {
		t.Errorf("policy error classified as %s", c.Code)
	}
	if !Classify(usb.ErrBusy).Retryable || Classify(apperr.Newf(apperr.InvalidArgument, "x")).Retryable {
		t.Error("retryable flag wrong")
	}
}

func TestValidateArgs(t *testing.T) {
	bad := []struct {
		name string
		args map[string]any
		code string
	}{
		{"nan", map[string]any{"v": math.NaN()}, apperr.InvalidArgument},
		{"inf", map[string]any{"v": math.Inf(1)}, apperr.InvalidArgument},
		{"2^53", map[string]any{"address": float64(1 << 53)}, ""},
		{"negative-address", map[string]any{"address": float64(-1)}, ""},
		{"negative-length", map[string]any{"length": -4}, ""},
		{"bad-hex", map[string]any{"address": "0xZZ"}, ""},
		{"hex-too-wide", map[string]any{"address": "0x1ffffffffffffffff"}, ""},
		{"overflow", map[string]any{"address": "0xfffffffffffffff0", "length": float64(0x100)}, apperr.BadAddress},
		{"nested", map[string]any{"a": []any{map[string]any{"address": "nope"}}}, ""},
		{"huge-string", map[string]any{"blob": strings.Repeat("x", 3<<20)}, apperr.InvalidArgument},
	}
	for _, c := range bad {
		t.Run("bad/"+c.name, func(t *testing.T) {
			err := ValidateArgs(c.args)
			if err == nil {
				t.Fatal("accepted")
			}
			code, _ := apperr.CodeOf(err)
			if code != apperr.InvalidArgument && code != apperr.BadAddress {
				t.Errorf("code %q", code)
			}
			if c.code != "" && code != c.code {
				t.Errorf("code %q, want %q", code, c.code)
			}
		})
	}
	good := []map[string]any{
		nil,
		{"address": "0x20000000", "length": 16},
		{"address": "536870912", "length": "0x10"},
		{"address": float64(0x20000000), "length": float64(4)},
		{"address": "0xfffffffffffffff0", "length": 16},
		{"address": uint64(0xfffffffffffffff0), "length": 16},
		{"path": "x.bin", "note": "hello"},
	}
	for i, args := range good {
		if err := ValidateArgs(args); err != nil {
			t.Errorf("good[%d] %v: %v", i, args, err)
		}
	}
}

func TestValidateArgsSchemaNumber(t *testing.T) {
	marked := `{"type":"object","properties":{"offset":{"type":"number","x-hwlab-number":true},"start":{"type":"integer"}}}`
	if err := ValidateArgsWithSchema(marked, map[string]any{"offset": 0.2, "start": float64(5)}); err != nil {
		t.Fatalf("marked number offset rejected: %v", err)
	}
	// A number-typed key without the marker keeps the address rules: probe and
	// flash plugins declare length/count as numbers but they are addresses.
	unmarked := `{"type":"object","properties":{"offset":{"type":"number"},"length":{"type":"number"},"count":{"type":"number"}}}`
	if err := ValidateArgsWithSchema(unmarked, map[string]any{"offset": 0.2}); err == nil {
		t.Fatal("unmarked fractional offset accepted")
	}
	if err := ValidateArgsWithSchema(unmarked, map[string]any{"length": 4.5}); err == nil {
		t.Fatal("unmarked fractional length accepted")
	}
	if err := ValidateArgsWithSchema(unmarked, map[string]any{"count": 2.5}); err == nil {
		t.Fatal("unmarked fractional count accepted")
	}
	if err := ValidateArgsWithSchema(marked, map[string]any{"offset": 0.2, "start": 0.5}); err == nil {
		t.Fatal("fractional integer-typed address accepted")
	}
	if err := ValidateArgs(map[string]any{"offset": 0.2}); err == nil {
		t.Fatal("fractional offset accepted without a schema")
	}
	// The schema only re-types top-level arguments.
	nested := map[string]any{"target": map[string]any{"offset": 0.2}}
	if err := ValidateArgsWithSchema(marked, nested); err == nil {
		t.Fatal("nested fractional offset accepted")
	}
}

// TestSCPIOffsetSchemasAreMarked pins the opt-in: only the SCPI offset
// properties carry the marker, so the rest of the core address checks stay on
// for every other plugin.
func TestSCPIOffsetSchemasAreMarked(t *testing.T) {
	info := (&scpiplugin.Plugin{}).Info()
	checked := 0
	for _, ms := range info.Methods {
		if ms.Capability != "Oscilloscope" || (ms.Name != "configure_channel" && ms.Name != "set_timebase") {
			continue
		}
		checked++
		args := map[string]any{"offset": 0.2}
		if ms.Name == "configure_channel" {
			args["channel"] = 1.0
		}
		if err := ValidateArgsWithSchema(ms.ArgsSchemaJson, args); err != nil {
			t.Errorf("%s.%s offset rejected: %v", ms.Capability, ms.Name, err)
		}
		if err := validateSchema(ms.ArgsSchemaJson, args); err != nil {
			t.Errorf("%s.%s schema rejects offset: %v", ms.Capability, ms.Name, err)
		}
	}
	if checked != 2 {
		t.Fatalf("checked %d SCPI methods, want configure_channel and set_timebase", checked)
	}
}

func TestResolveCLITextFollowsTheSchema(t *testing.T) {
	schema := `{"type":"object","properties":{"address":{},"data":{"type":"string"},"length":{"type":"number"},"verify":{"type":"boolean"}}}`
	args := map[string]any{
		"address": CLIText{Text: "0x20000000", Value: float64(0x20000000)},
		"data":    CLIText{Text: "12345678", Value: float64(12345678)},
		"length":  CLIText{Text: "4", Value: float64(4)},
		"verify":  CLIText{Text: "false", Value: false},
		"extra":   CLIText{Text: "0012", Value: float64(12)},
		"base":    CLIText{Text: "0100000", Value: float64(32768)}, // octal to YAML
	}
	ResolveCLIText(schema, args)
	want := map[string]any{"address": float64(0x20000000), "data": "12345678", "length": float64(4), "verify": false, "extra": float64(12), "base": "0100000"}
	if fmt.Sprint(args) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", args, want)
	}
	if err := validateSchema(schema, args); err != nil {
		t.Fatal(err)
	}
	noSchema := map[string]any{"data": CLIText{Text: "0x00ff", Value: float64(255)}}
	ResolveCLIText("", noSchema)
	if noSchema["data"] != float64(255) {
		t.Errorf("without a schema the scalar reading is kept: %v", noSchema)
	}
}

// What leaves the core is one spelling per number, and nothing a plugin would
// ignore: "0100000" used to be checked as 100000 and programmed at 32768, and
// --base to a plugin that reads address programmed the start of flash.
func TestPreparedArgsAreCanonical(t *testing.T) {
	a := &App{}
	spec := func(method, schema string) *pluginv1.MethodSpec {
		return &pluginv1.MethodSpec{Capability: pluginv1.CapFlashProgramming, Name: method, ArgsSchemaJson: schema}
	}
	args := map[string]any{"address": " 100000 ", "length": 64.0, "note": "0100", "list": []any{map[string]any{"offset": "0X0010"}}}
	if err := a.prepareArgs(spec("read", `{"type":"object","properties":{"address":{},"length":{}}}`), &args, false); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"address": "0x186a0", "length": 64.0, "note": "0100", "list": []any{map[string]any{"offset": "0x10"}}}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("got %v, want %v", args, want)
	}
	code := func(err error) string { c, _ := apperr.CodeOf(err); return c }
	const erase = `{"type":"object","properties":{"address":{},"length":{"type":"number"},"confirm":{"type":"string"}}}`
	for what, bad := range map[string]map[string]any{
		"leading zero":       {"address": "0100000"},
		"leading zero (CLI)": {"address": CLIText{Text: "0100000", Value: 32768.0}},
		"undeclared base":    {"base": "0x8000"},
		"undeclared file":    {"address": "0x0", "path": "x.bin"},
	} {
		if err := a.prepareArgs(spec("erase", erase), &bad, false); code(err) != apperr.InvalidArgument {
			t.Errorf("%s: %v", what, err)
		}
	}
	ok := map[string]any{"address": "0x0", "length": 4096.0, "confirm": "erase", "timeout_ms": 5.0}
	if err := a.prepareArgs(spec("erase", erase), &ok, false); err != nil {
		t.Error(err)
	}
}

func TestParseUint64(t *testing.T) {
	for in, want := range map[string]uint64{"0": 0, "16": 16, "0x10": 16, "0XFF": 255, "0xffffffffffffffff": math.MaxUint64} {
		got, err := ParseUint64(in)
		if err != nil || got != want {
			t.Errorf("%q -> %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "-1", "0x", "0x10000000000000000", "abc", "1.5", "0100000", "1_000", "0b1"} {
		if _, err := ParseUint64(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestConfineFiles(t *testing.T) {
	a := internalApp(t)
	root := a.ArtifactsRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	denied := []string{"../../x.bin", "a/../../../x.bin", "/etc/passwd", filepath.Join(outside, "x.bin"), "/proc/self/environ", filepath.Join(root, "escape", "x.bin"), filepath.Join(root, "..", "evil")}
	for _, p := range denied {
		for _, key := range []string{"path", "backup", "backup_path", "dir", "file"} {
			_, err := a.confineFiles(map[string]any{key: p})
			if code, _ := apperr.CodeOf(err); code != apperr.PathDenied {
				t.Errorf("%s=%q: %v", key, p, err)
			}
		}
	}
	for _, p := range []string{"/etc/passwd", filepath.Join(root, "escape", "x.bin")} {
		if _, err := a.confineFiles(map[string]any{"path": p}); err == nil || !strings.Contains(err.Error(), root) || !strings.Contains(err.Error(), "copy the file") {
			t.Errorf("%q: the refusal must name the artifacts directory and say how to get the file in: %v", p, err)
		}
	}

	out, err := a.confineFiles(map[string]any{"path": "bk/fw.bin", "address": "0x10"})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := out["path"].(string)
	if !strings.HasPrefix(p, root+string(filepath.Separator)) {
		t.Errorf("relative path not placed under artifacts: %q", p)
	}
	if out["address"] != "0x10" {
		t.Error("non-file argument modified")
	}
	in := filepath.Join(root, "inside.bin")
	out, err = a.confineFiles(map[string]any{"path": in})
	if err != nil || out["path"] != in {
		t.Errorf("absolute inside path: %v %v", out, err)
	}
}

func TestCheckExperimentPath(t *testing.T) {
	a := internalApp(t)
	ok := filepath.Join(a.Cfg.Home, "e.yaml")
	if err := os.WriteFile(ok, []byte("name: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CheckExperimentPath(ok); err != nil {
		t.Errorf("inside home: %v", err)
	}
	for _, p := range []string{"/etc/passwd", "/etc/hosts.yaml", filepath.Join(a.Cfg.Home, "e.txt")} {
		if _, err := a.CheckExperimentPath(p); err == nil {
			t.Errorf("%s accepted", p)
		}
	}
	other := filepath.Join(t.TempDir(), "o.yaml")
	if err := os.WriteFile(other, []byte("name: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CheckExperimentPath(other); err == nil {
		t.Error("yaml outside home and cwd accepted")
	}
}

func TestArtifactsBoundedAndConfined(t *testing.T) {
	a := internalApp(t)
	root := a.ArtifactsRoot()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 100<<10)
	for i := range data {
		data[i] = byte(i)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "big.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	list, err := a.ListArtifacts("")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range list {
		if it.Ref == "file/sub/big.bin" {
			found = true
		}
		if it.Name == "link" {
			t.Error("symlink listed")
		}
	}
	if !found {
		t.Fatalf("big.bin not listed: %+v", list)
	}

	info, err := a.ArtifactInfo("file/sub/big.bin")
	if err != nil || info.Size != int64(len(data)) || len(info.SHA256) != 64 {
		t.Fatalf("info: %+v %v", info, err)
	}
	ch, err := a.ReadArtifact("file/sub/big.bin", 10, 16, "hex")
	if err != nil || ch.Length != 16 || ch.EOF || ch.Data != "0a0b0c0d0e0f10111213141516171819" {
		t.Fatalf("chunk: %+v %v", ch, err)
	}
	ch, err = a.ReadArtifact("file/sub/big.bin", int64(len(data))-4, 64, "hex")
	if err != nil || ch.Length != 4 || !ch.EOF {
		t.Fatalf("tail: %+v %v", ch, err)
	}
	if _, err := a.ReadArtifact("file/sub/big.bin", 0, MaxArtifactRead+1, "hex"); err == nil {
		t.Error("read above the limit accepted")
	}
	if _, err := a.ReadArtifact("file/sub/big.bin", -1, 4, "hex"); err == nil {
		t.Error("negative offset accepted")
	}
	if _, err := a.ReadArtifact("file/sub/big.bin", 0, 4, "base64"); err == nil {
		t.Error("unknown encoding accepted")
	}
	for _, ref := range []string{"file/../x", "file/../../etc/passwd", "file//etc/passwd", "file/link", "file/sub", "file/", "session/", "session/x", "nothing"} {
		if _, err := a.ReadArtifact(ref, 0, 4, "hex"); err == nil {
			t.Errorf("ref %q readable", ref)
		}
	}
}
