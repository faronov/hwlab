package jn516xplugin

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/usb"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
)

func fast(t *testing.T) {
	t.Helper()
	h, sm, st := jnbl.EntryHold, jnbl.EntrySample, jnbl.EntryStep
	so, mp, es, er := syncTimeout, manualPoll, extensionStart, extensionReturn
	se, dq := jnbl.SectorEraseTimeout, jnbl.DrainQuiet
	jnbl.SectorEraseTimeout, jnbl.DrainQuiet = 50*time.Millisecond, 10*time.Millisecond
	jnbl.EntryHold, jnbl.EntrySample, jnbl.EntryStep = time.Millisecond, time.Millisecond, time.Millisecond
	syncTimeout, manualPoll, extensionStart, extensionReturn = 20*time.Millisecond, 5*time.Millisecond, time.Millisecond, time.Millisecond
	t.Cleanup(func() {
		jnbl.EntryHold, jnbl.EntrySample, jnbl.EntryStep = h, sm, st
		syncTimeout, manualPoll, extensionStart, extensionReturn = so, mp, es, er
		jnbl.SectorEraseTimeout, jnbl.DrainQuiet = se, dq
	})
}

func newPlugin(t *testing.T, es ...Entry) *Plugin {
	t.Helper()
	fast(t)
	t.Setenv("HWLAB_HOME", t.TempDir())
	return NewWith(func() []Entry { return es }, defaultOpen)
}

// wiredSim is a JN5169 running its application, wired like the default
// entry (DTR->MISO, RTS->RESET_N, direct).
func wiredSim() (*jnbl.Sim, Entry) {
	s := jnbl.NewSim()
	s.Wiring = defaultWiring
	s.ManualReset(false)
	return s, Entry{ID: "dut", Sim: s, Wiring: defaultWiring, Baud: defaultBaud}
}

func call(t *testing.T, p *Plugin, dev, method string, args map[string]any) (map[string]any, error) {
	t.Helper()
	capName, m, _ := strings.Cut(method, ".")
	if args == nil {
		args = map[string]any{}
	}
	st, err := structpb.NewStruct(args)
	if err != nil {
		t.Fatal(err)
	}
	r, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{DeviceId: dev, Capability: capName, Method: m, Args: st})
	if err != nil {
		return nil, err
	}
	return r.GetResult().AsMap(), nil
}

func must(t *testing.T, p *Plugin, dev, method string, args map[string]any) map[string]any {
	t.Helper()
	r, err := call(t, p, dev, method, args)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return r
}

func wantCode(t *testing.T, err error, c codes.Code, sub string) {
	t.Helper()
	if status.Code(err) != c || !strings.Contains(err.Error(), sub) {
		t.Fatalf("want %v containing %q, got %v", c, sub, err)
	}
}

func installExtension(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(ExtensionDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ExtensionDir(), "FlashProgrammerExtension_JN5169.bin"), jnbl.SimExtension(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fw.bin")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParsePorts(t *testing.T) {
	es := parsePorts("z=/dev/cu.usbserial-1@115200:rts-dtr/crossed, b=/dev/ttyUSB1, bad=, m=COM3:manual, d=/dev/x@99")
	if len(es) != 3 || es[0].Port != "/dev/cu.usbserial-1" || es[0].Baud != 115200 || es[0].Wiring != (jnbl.Wiring{Entry: jnbl.EntryRTSDTR, Circuit: jnbl.CircuitCrossed}) ||
		es[1].Wiring != defaultWiring || es[1].Baud != defaultBaud || es[2].Port != "COM3" || es[2].Wiring.Entry != jnbl.EntryManual {
		t.Fatalf("%+v", es)
	}
}

func TestDiscoverIDs(t *testing.T) {
	es := discover([]usb.SerialPort{
		{TTY: "/dev/cu.SLAB_USBtoUART", VID: 0x10c4, PID: 0xea60, Serial: "0001", Location: "20-1", Interface: 0},
		{TTY: "/dev/cu.usbserial-0001", VID: 0x10c4, PID: 0xea60, Serial: "0001", Location: "20-1", Interface: 0},
		{TTY: "/dev/cu.usbserial-A10KX", VID: 0x0403, PID: 0x6001, Serial: "A10KXYZ1", Location: "20-2", Interface: 0},
		{TTY: "/dev/cu.usbserial-3", VID: 0x067b, PID: 0x2303, Location: "20-3", Interface: 0},
		{TTY: "/dev/cu.usbmodem1", VID: 0x303a, PID: 0x1001, Location: "20-4"},
	})
	if len(es) != 3 || es[0].ID != "cp210x-loc20-1" || es[0].Port != "/dev/cu.usbserial-0001" || len(es[0].AltPorts) != 1 ||
		es[1].ID != "ftdi-A10KXYZ1" || es[2].ID != "pl2303-loc20-3" || !es[2].Candidate {
		t.Fatalf("%+v", es)
	}
}

func TestIdentifyEntersBootloaderAndSwitchesBaud(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	r := must(t, p, "dut", "TargetIdentify.identify", nil)
	if r["chip"] != "JN5169" || r["mac"] != "00:15:8D:00:01:02:03:04" || r["flash_bytes"] != float64(512<<10) || r["baud"] != float64(1000000) ||
		r["lines_atomic"] != true || r["writable"] != true || r["firmware_id"] != "0x0F03000B" || r["customer_mac"] != "not programmed" {
		t.Fatalf("%v", r)
	}
	if s.ChipBaud() != 1000000 || s.Boots[len(s.Boots)-1] != "bootloader" {
		t.Fatalf("baud %d boots %v", s.ChipBaud(), s.Boots)
	}
	devs, _ := p.ListDevices(context.Background())
	if l := devs[0].GetLastSeen(); devs[0].Serial != "" || devs[0].Properties["mac"] != "" || l.GetIdentity() != "00:15:8D:00:01:02:03:04" || l.GetChip() != "JN5169" || l.GetTime() == "" {
		t.Fatalf("%v", devs[0])
	}
	if r := must(t, p, "dut", "TargetIdentify.identify", map[string]any{"baud": float64(115200)}); r["baud"] != float64(115200) {
		t.Fatalf("%v", r)
	}
}

func TestEntryWiringsAndCircuits(t *testing.T) {
	for _, w := range []jnbl.Wiring{{Entry: jnbl.EntryRTSDTR, Circuit: jnbl.CircuitDirect}, {Entry: jnbl.EntryDTRRTS, Circuit: jnbl.CircuitInverted},
		{Entry: jnbl.EntryDTRRTS, Circuit: jnbl.CircuitCrossed}} {
		s, e := wiredSim()
		s.Wiring = w
		p := newPlugin(t, e)
		_, err := call(t, p, "dut", "TargetIdentify.identify", nil)
		wantCode(t, err, codes.Unavailable, "did not start the bootloader")
		if r := must(t, p, "dut", "TargetIdentify.identify", map[string]any{"bsl_entry": string(w.Entry), "entry_circuit": string(w.Circuit)}); r["chip"] != "JN5169" {
			t.Fatalf("%v: %v", w, r)
		}
	}
}

func TestManualEntryWaitsForTheUser(t *testing.T) {
	s, e := wiredSim()
	s.Wiring = jnbl.Wiring{Entry: jnbl.EntryManual}
	p := newPlugin(t, e)
	_, err := call(t, p, "dut", "TargetIdentify.identify", map[string]any{"bsl_entry": "manual"})
	wantCode(t, err, codes.Unavailable, "hold SPI MISO low")
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.ManualReset(true)
	}()
	r := must(t, p, "dut", "TargetIdentify.identify", map[string]any{"bsl_entry": "manual", "manual_wait_ms": float64(5000)})
	if r["chip"] != "JN5169" {
		t.Fatalf("%v", r)
	}
	// The session leaves the bootloader at 38400 Bd, where the next one asks
	// first: nobody resets the chip in between.
	r = must(t, p, "dut", "TargetIdentify.identify", map[string]any{"bsl_entry": "manual"})
	if _, resynced := r["resynced_at_baud"]; resynced || s.ChipBaud() != romBaud {
		t.Fatalf("%v", r)
	}
}

func TestBackupAndSectorProgramKeepData(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	img := jnbl.SimImage(0x12000 - 4)
	copy(s.Flash, img[4:])
	orig := append([]byte(nil), s.Flash...)
	r := must(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()})
	bk := r["path"].(string)
	if r["sha256"] != shaHex(orig) || r["identical_reads"] != true || r["eeprom_included"] != false || !strings.Contains(r["eeprom_skipped"].(string), "FlashProgrammerExtension_JN5169.bin") {
		t.Fatalf("%v", r)
	}
	if b, _ := os.ReadFile(bk); !bytes.Equal(b, orig) {
		t.Fatal("backup bytes")
	}
	if st, _ := os.Stat(bk); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	// Only the later sectors change.
	for i := 0x9000; i < len(img); i++ {
		img[i] ^= 0x55
	}
	fw := writeFile(t, img)
	_, err := call(t, p, "dut", "FlashProgramming.program", map[string]any{"path": fw, "backup": bk})
	wantCode(t, err, codes.PermissionDenied, "program-flash")
	_, err = call(t, p, "dut", "FlashProgramming.program", map[string]any{"path": fw, "confirm": tokProgram})
	wantCode(t, err, codes.PermissionDenied, "backup")
	r = must(t, p, "dut", "FlashProgramming.program", map[string]any{"path": fw, "dry_run": true})
	if r["dry_run"] != true || r["sectors_changed"] != float64(2) || r["sectors_unchanged"] != float64(1) || len(s.SectorErases) != 0 {
		t.Fatalf("%v", r)
	}
	r = must(t, p, "dut", "FlashProgramming.program", map[string]any{"path": fw, "confirm": tokProgram, "backup": bk})
	if r["verified"] != true || r["sectors_changed"] != float64(2) {
		t.Fatalf("%v", r)
	}
	if !bytes.Equal(s.Flash[:len(img)-4], img[4:]) || !bytes.Equal(s.Flash[0x48000:], orig[0x48000:]) || !bytes.Equal(s.Flash[len(img)-4:0x18000], orig[len(img)-4:0x18000]) {
		t.Fatal("the image must be written and every other byte kept")
	}
	if len(s.SectorErases) != 2 || s.SectorErases[0] != 2 || s.SectorErases[1] != 1 || s.ChipErases != 0 {
		t.Fatalf("only changed sectors, highest first: %v", s.SectorErases)
	}
	r = must(t, p, "dut", "FlashProgramming.verify", map[string]any{"path": fw})
	if r["match"] != true || r["prefixed_image"] != true {
		t.Fatalf("%v", r)
	}
	r = must(t, p, "dut", "FlashProgramming.read", map[string]any{"address": "0x48000", "length": float64(16)})
	if r["data"] != hex.EncodeToString(orig[0x48000:0x48010]) {
		t.Fatalf("%v", r)
	}
	// Restore puts the original back.
	r = must(t, p, "dut", "FlashProgramming.restore", map[string]any{"path": bk, "confirm": tokRestore})
	if r["flash_matches_backup"] != true || !bytes.Equal(s.Flash, orig) {
		t.Fatalf("%v", r)
	}
}

func TestProgramRefusals(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	bk := must(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir(), "eeprom": "false"})["path"].(string)
	other := jnbl.SimImage(0x100)
	other[0], other[3] = 0x07, 0x08
	_, err := call(t, p, "dut", "FlashProgramming.program", map[string]any{"path": writeFile(t, other), "confirm": tokProgram, "backup": bk})
	wantCode(t, err, codes.FailedPrecondition, "another part")
	_, err = call(t, p, "dut", "FlashProgramming.program", map[string]any{"data": "00112233", "confirm": tokProgram, "backup": bk})
	wantCode(t, err, codes.InvalidArgument, "format=raw")
	// A backup of another chip is refused.
	q := newPlugin(t, Entry{ID: "b", Sim: func() *jnbl.Sim { x := jnbl.NewSim(); x.Index[0x585] = 9; return x }(), Wiring: jnbl.Wiring{Entry: jnbl.EntryManual}, Baud: defaultBaud})
	_, err = call(t, q, "b", "FlashProgramming.program", map[string]any{"path": writeFile(t, jnbl.SimImage(0x100)), "confirm": tokProgram, "backup": bk})
	wantCode(t, err, codes.FailedPrecondition, "another chip")
	// erase=chip needs its own token and reports what it loses.
	fw := writeFile(t, jnbl.SimImage(0x100))
	_, err = call(t, p, "dut", "FlashProgramming.program", map[string]any{"path": fw, "confirm": tokProgram, "backup": bk, "erase": "chip"})
	wantCode(t, err, codes.PermissionDenied, tokEraseChip)
	r := must(t, p, "dut", "FlashProgramming.program", map[string]any{"path": fw, "confirm": tokProgram, "confirm_config": tokEraseChip, "backup": bk, "erase": "chip"})
	if r["verified"] != true || s.ChipErases != 1 || !jnbl.Blank(s.Flash[0x48000:0x48200]) || len(r["lost_sectors_outside_image"].([]any)) != 2 {
		t.Fatalf("%v", r)
	}
}

func TestSectorEraseUnsupportedErasesNothing(t *testing.T) {
	s, e := wiredSim()
	s.SectorEraseUnsupported = true
	p := newPlugin(t, e)
	orig := append([]byte(nil), s.Flash...)
	bk := must(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()})["path"].(string)
	img := jnbl.SimImage(0x100)
	img[0x80] ^= 0xFF
	_, err := call(t, p, "dut", "FlashProgramming.program", map[string]any{"path": writeFile(t, img), "confirm": tokProgram, "backup": bk})
	wantCode(t, err, codes.FailedPrecondition, "nothing was erased")
	if !bytes.Equal(s.Flash, orig) {
		t.Fatal("flash changed")
	}
	// An unanswered erase is not reported as harmless.
	s.SectorEraseUnsupported, s.SectorEraseSilent = false, true
	_, err = call(t, p, "dut", "FlashProgramming.program", map[string]any{"path": writeFile(t, img), "confirm": tokProgram, "backup": bk})
	wantCode(t, err, codes.Unavailable, "state is unknown")
}

func TestReadsMustAgree(t *testing.T) {
	s, e := wiredSim()
	s.FlipReadAt = 4100
	p := newPlugin(t, e)
	_, err := call(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()})
	wantCode(t, err, codes.DataLoss, "no backup was stored")
}

func TestEEPROMThroughExtension(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	_, err := call(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir(), "eeprom": "true"})
	wantCode(t, err, codes.FailedPrecondition, "FlashProgrammerExtension_JN5169.bin")
	_, err = call(t, p, "dut", "FlashProgramming.read", map[string]any{"space": "eeprom", "length": float64(64)})
	wantCode(t, err, codes.FailedPrecondition, "not distributed with hwlab")
	installExtension(t)
	eep := append([]byte(nil), s.EEPROM...)
	r := must(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()})
	bk := r["path"].(string)
	if r["eeprom_included"] != true || r["eeprom_sha256"] != shaHex(eep) || s.ChipBaud() != 1000000 {
		t.Fatalf("%v baud %d", r, s.ChipBaud())
	}
	r = must(t, p, "dut", "FlashProgramming.read", map[string]any{"space": "eeprom", "address": float64(64), "length": float64(64)})
	if r["data"] != hex.EncodeToString(eep[64:128]) {
		t.Fatalf("%v", r)
	}
	_, err = call(t, p, "dut", "FlashProgramming.erase", map[string]any{"mode": "eeprom", "confirm": tokEraseSectors, "backup": bk})
	wantCode(t, err, codes.PermissionDenied, tokEraseEEPROM)
	r = must(t, p, "dut", "FlashProgramming.erase", map[string]any{"mode": "eeprom", "confirm": tokEraseEEPROM, "backup": bk})
	if !jnbl.Blank(s.EEPROM) || r["eeprom_uniform_byte"] != "0xFF" {
		t.Fatalf("%v", r)
	}
	_, err = call(t, p, "dut", "FlashProgramming.restore", map[string]any{"path": bk, "confirm": tokRestore, "include_eeprom": true})
	wantCode(t, err, codes.PermissionDenied, tokRestoreEEPROM)
	r = must(t, p, "dut", "FlashProgramming.restore", map[string]any{"path": bk, "confirm": tokRestore, "include_eeprom": true, "confirm_config": tokRestoreEEPROM})
	if r["eeprom_matches_backup"] != true || !bytes.Equal(s.EEPROM, eep) || r["sectors_changed"] != float64(1) {
		t.Fatalf("%v", r)
	}
	// The link is back at speed with the flash selected after the extension.
	if r := must(t, p, "dut", "FlashProgramming.read", map[string]any{"length": float64(16)}); r["data"] != hex.EncodeToString(s.Flash[:16]) || s.ChipBaud() != 1000000 {
		t.Fatalf("%v", r)
	}
}

func TestMACWriteIsOneTime(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	installExtension(t)
	mac := "00:15:8D:00:AA:BB:CC:DD"
	r := must(t, p, "dut", "FlashProgramming.mac_write", map[string]any{"mac": mac, "dry_run": true})
	if r["request_hex"] != "0507"+"00158d00aabbccdd"+"ffffffffffffffff" || s.Commands[jnbl.MsgIndexSectorWrite] != 0 {
		t.Fatalf("%v", r)
	}
	_, err := call(t, p, "dut", "FlashProgramming.mac_write", map[string]any{"mac": mac})
	wantCode(t, err, codes.PermissionDenied, tokMAC)
	r = must(t, p, "dut", "FlashProgramming.mac_write", map[string]any{"mac": mac, "confirm": tokMAC})
	if r["verified"] != true {
		t.Fatalf("%v", r)
	}
	if r := must(t, p, "dut", "TargetIdentify.identify", nil); r["mac"] != mac || r["factory_mac"] != "00:15:8D:00:01:02:03:04" {
		t.Fatalf("%v", r)
	}
	_, err = call(t, p, "dut", "FlashProgramming.mac_write", map[string]any{"mac": "00:15:8D:00:AA:BB:CC:DE", "confirm": tokMAC})
	wantCode(t, err, codes.FailedPrecondition, "already programmed")
}

func TestEraseSectorsAndChip(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	bk := must(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()})["path"].(string)
	_, err := call(t, p, "dut", "FlashProgramming.erase", map[string]any{"address": "0x48001", "length": float64(1), "confirm": tokEraseSectors, "backup": bk})
	wantCode(t, err, codes.InvalidArgument, "aligned")
	_, err = call(t, p, "dut", "FlashProgramming.erase", map[string]any{"address": "0x48000", "length": 8192.5, "confirm": tokEraseSectors, "backup": bk})
	wantCode(t, err, codes.InvalidArgument, "8192.5")
	_, err = call(t, p, "dut", "FlashProgramming.erase", map[string]any{"address": "0", "length": "0x80000", "confirm": tokEraseSectors, "backup": bk})
	wantCode(t, err, codes.PermissionDenied, tokEraseChip)
	r := must(t, p, "dut", "FlashProgramming.erase", map[string]any{"address": "0x48000", "length": float64(1), "confirm": tokEraseSectors, "backup": bk})
	if r["blank_verified"] != true || !jnbl.Blank(s.Flash[0x48000:0x50000]) || jnbl.Blank(s.Flash[:16]) {
		t.Fatalf("%v", r)
	}
	r = must(t, p, "dut", "FlashProgramming.erase", map[string]any{"mode": "chip", "confirm": tokEraseChip, "backup": bk})
	if r["blank_verified"] != true || !jnbl.Blank(s.Flash) || jnbl.Blank(s.EEPROM) {
		t.Fatalf("%v", r)
	}
}

func TestResetLeavesBootloader(t *testing.T) {
	s, e := wiredSim()
	p := newPlugin(t, e)
	if err := p.OpenDevice(context.Background(), "dut", nil); err != nil {
		t.Fatal(err)
	}
	r := must(t, p, "dut", "FlashProgramming.reset", nil)
	if r["via"] != "RESET request" || s.InBootloader() || s.LastBoot() != "app" {
		t.Fatalf("%v %v", r, s.Boots)
	}
	_, err := call(t, p, "dut", "TargetIdentify.identify", nil)
	wantCode(t, err, codes.FailedPrecondition, "left the bootloader")
	_ = p.CloseDevice(context.Background(), "dut")
}

func TestCodeReadProtectionIsReadOnly(t *testing.T) {
	s, e := wiredSim()
	s.IndexProtected = true
	p := newPlugin(t, e)
	r := must(t, p, "dut", "TargetIdentify.identify", nil)
	if r["writable"] != false || !strings.Contains(r["read_only_reason"].(string), "code read protection") {
		t.Fatalf("%v", r)
	}
	_, err := call(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()})
	wantCode(t, err, codes.FailedPrecondition, "cannot be read")
	installExtension(t)
	_, err = call(t, p, "dut", "FlashProgramming.mac_write", map[string]any{"mac": "00:15:8D:00:AA:BB:CC:DD", "confirm": tokMAC})
	wantCode(t, err, codes.FailedPrecondition, "modification refused")
	if s.Commands[jnbl.MsgIndexSectorWrite]+s.Commands[jnbl.MsgRAMWrite] != 0 {
		t.Fatal("nothing may be written to a protected chip")
	}
}

func TestReadProtectedPartIsProgrammedBlind(t *testing.T) {
	s, e := wiredSim()
	s.IndexProtected = true
	p := newPlugin(t, e)
	img := jnbl.SimImage(0x12000 - 4)
	fw := writeFile(t, img)
	args := func(kv ...any) map[string]any {
		m := map[string]any{"path": fw, "write_only": true, "erase": "chip", "confirm": tokProgram, "confirm_config": tokBlind}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	_, err := call(t, p, "dut", "FlashProgramming.program", args("write_only", false))
	wantCode(t, err, codes.FailedPrecondition, "write_only=true")
	_, err = call(t, p, "dut", "FlashProgramming.program", args("confirm_config", tokEraseChip))
	wantCode(t, err, codes.PermissionDenied, tokBlind)
	_, err = call(t, p, "dut", "FlashProgramming.program", args("erase", "sectors"))
	wantCode(t, err, codes.InvalidArgument, "erase=chip")
	_, err = call(t, p, "dut", "FlashProgramming.program", args("path", writeFile(t, img[4:])))
	wantCode(t, err, codes.InvalidArgument, "firmware id")
	must(t, p, "dut", "FlashProgramming.program", args("dry_run", true))
	if s.ChipErases != 0 {
		t.Fatal("nothing may be erased before every check passed")
	}
	r := must(t, p, "dut", "FlashProgramming.program", args())
	if r["verified"] != false || s.ChipErases != 1 || !bytes.Equal(s.Flash[:len(img)-4], img[4:]) {
		t.Fatalf("%v", r)
	}

	// Entered by hand: the refused RESET leaves a written image, not a failure.
	s, e = wiredSim()
	s.IndexProtected, s.Wiring = true, jnbl.Wiring{Entry: jnbl.EntryManual}
	s.ManualReset(true)
	p = newPlugin(t, e)
	r = must(t, p, "dut", "FlashProgramming.program", args("reset_after", true, "bsl_entry", "manual"))
	if r["reset_error"] == nil || !bytes.Equal(s.Flash[:len(img)-4], img[4:]) {
		t.Fatalf("%v", r)
	}

	s, e = wiredSim()
	p = newPlugin(t, e)
	_, err = call(t, p, "dut", "FlashProgramming.program", args())
	wantCode(t, err, codes.FailedPrecondition, "level 1")
	if s.ChipErases != 0 {
		t.Fatal("an unprotected part needs a backup")
	}
}

func TestNativeEEPROMNeedsNoExtension(t *testing.T) {
	s, e := wiredSim()
	s.BLVersion |= jnbl.CapEEPROM
	p := newPlugin(t, e)
	r := must(t, p, "dut", "FlashProgramming.read", map[string]any{"space": "eeprom", "length": float64(64)})
	if r["data"] != hex.EncodeToString(s.EEPROM[:64]) || s.Commands[jnbl.MsgRun] != 0 {
		t.Fatalf("%v", r)
	}
	if r := must(t, p, "dut", "FlashProgramming.backup", map[string]any{"dir": t.TempDir()}); r["eeprom_included"] != true {
		t.Fatalf("%v", r)
	}
}

func TestMemoryReadWindows(t *testing.T) {
	_, e := wiredSim()
	p := newPlugin(t, e)
	r := must(t, p, "dut", "MemoryAccess.read", map[string]any{"address": "0x01001580", "length": float64(8)})
	if r["data"] != "00158d0001020304" || r["region"] != "index sector (settings, MACs)" {
		t.Fatalf("%v", r)
	}
	_, err := call(t, p, "dut", "MemoryAccess.read", map[string]any{"address": "0x010015C0", "length": float64(16)})
	wantCode(t, err, codes.PermissionDenied, "allow_peripheral")
}

func TestOtherPluginsChipGuard(t *testing.T) {
	fast(t)
	t.Setenv("HWLAB_HOME", t.TempDir())
	s, _ := wiredSim()
	_ = os.MkdirAll(filepath.Join(hwlabHome(), "cache"), 0o700)
	_ = os.WriteFile(filepath.Join(hwlabHome(), "cache", "tibsl-identity.json"), []byte(`{"cp210x-loc1":{"chip":"CC2652P","identified_utc":"2026-11-19T00:00:00Z"}}`), 0o600)
	open := func(Entry, jnbl.Wiring) (*Conn, error) {
		return defaultOpen(Entry{Sim: s}, defaultWiring)
	}
	p := NewWith(func() []Entry {
		return []Entry{{ID: "cp210x-loc1", Port: "/dev/null", Wiring: defaultWiring, Baud: defaultBaud, Candidate: true}}
	}, open)
	devs, _ := p.ListDevices(context.Background())
	if !strings.Contains(devs[0].Properties["other_plugin_identified_chip"], "CC2652P") {
		t.Fatalf("%v", devs[0].Properties)
	}
	_, err := call(t, p, "cp210x-loc1", "TargetIdentify.identify", nil)
	wantCode(t, err, codes.FailedPrecondition, "allow_other_chip")
	if r := must(t, p, "cp210x-loc1", "TargetIdentify.identify", map[string]any{"allow_other_chip": true}); r["chip"] != "JN5169" {
		t.Fatalf("%v", r)
	}
}

// expecting calls a method the way the core does for a device that was
// selected by a chip seen there earlier.
func expecting(t *testing.T, p *Plugin, dev, identity, method string, args map[string]any) error {
	t.Helper()
	c, m, _ := strings.Cut(method, ".")
	st, err := structpb.NewStruct(args)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Invoke(context.Background(), &pluginv1.InvokeRequest{DeviceId: dev, Capability: c, Method: m, Args: st, ExpectIdentity: identity})
	return err
}

// Board A was identified, board B sits behind the same bridge now. Selecting A
// by its MAC must not burn B's one-time programmable word.
func TestMACWriteRefusesAReplacedBoard(t *testing.T) {
	_, e := wiredSim()
	p := newPlugin(t)
	p.list = func() []Entry { return []Entry{e} }
	installExtension(t)
	a := must(t, p, "dut", "TargetIdentify.identify", nil)["factory_mac"].(string)
	b, other := wiredSim()
	b.Index[jnbl.AddrFactoryMAC-jnbl.IndexSectorBase+7] = 0x99
	e = other
	burn := map[string]any{"mac": "00:15:8D:00:AA:BB:CC:DD", "confirm": tokMAC}
	wantCode(t, expecting(t, p, "dut", a, "FlashProgramming.mac_write", burn), codes.FailedPrecondition, "00:15:8D:00:01:02:03:99 is connected now")
	if b.Commands[jnbl.MsgIndexSectorWrite]+b.Commands[jnbl.MsgRAMWrite] != 0 {
		t.Fatal("the other board was written to")
	}
	if err := expecting(t, p, "dut", "00158d0001020399", "FlashProgramming.mac_write", burn); err != nil {
		t.Fatalf("the expected chip: %v", err)
	}
	// After that both of its MACs identify it.
	for _, id := range []string{"00158d0001020399", "00158d00aabbccdd"} {
		if err := expecting(t, p, "dut", id, "TargetIdentify.identify", nil); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
}
