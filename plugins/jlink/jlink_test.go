package jlink

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/faronov/hwlab/internal/adiv5"
	"github.com/faronov/hwlab/internal/testutil"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	"github.com/faronov/hwlab/pkg/pluginsdk"
)

// fakeCmd records scripts and replies with canned output.
type fakeCmd struct {
	mu       sync.Mutex
	missing  bool
	out      string
	runs     []run
	started  []Target
	rttAddrs []uint64
	stopped  int
	reply    func(script []string) string // overrides out when set
	err      error                        // returned by Run
	dbErr    error                        // returned by DeviceDatabase
	dbCalls  int
}

// testDeviceDB is a slice of SEGGER's ExpDevListXML output (V9.24a).
const testDeviceDB = `<DeviceDatabase>
  <VendorInfo Name="Unspecified" >
    <DeviceInfo Name="Cortex-M0" Core="Cortex-M0" >
      <AliasInfo Name="ARMCM0" />
    </DeviceInfo>
    <DeviceInfo Name="Cortex-M33" Core="Cortex-M33" >
    </DeviceInfo>
    <DeviceInfo Name="X" Core="Cortex-M4" >
    </DeviceInfo>
  </VendorInfo >
  <VendorInfo Name="Nordic Semi" >
    <DeviceInfo Name="nRF52840_xxAA" Core="Cortex-M4" WorkRAMStartAddr="0x20000000" WorkRAMSize="0x00040000" >
      <FlashBankInfo StartAddr="0x00000000" Size="0x00100000" />
      <FlashBankInfo StartAddr="0x10001000" Size="0x00001000" />
      <FlashBankInfo StartAddr="0x12000000" Size="0x04000000" />
    </DeviceInfo>
    <DeviceInfo Name="nRF5340_xxAA_APP" Core="Cortex-M33" WorkRAMStartAddr="0x20000000" WorkRAMSize="0x00080000" >
      <FlashBankInfo StartAddr="0x00FF8000" Size="0x00000100" />
      <FlashBankInfo StartAddr="0x00FF8100" Size="0x00000300" />
      <FlashBankInfo StartAddr="0x00000000" Size="0x00100000" />
    </DeviceInfo>
  </VendorInfo >
  <VendorInfo Name="PHYPLUS" >
    <DeviceInfo Name="PHY6222" Core="Cortex-M0" WorkRAMStartAddr="0x1FFFC000" WorkRAMSize="0x00004000" >
      <FlashBankInfo StartAddr="0x11000000" Size="0x00080000" />
    </DeviceInfo>
  </VendorInfo >
  <VendorInfo Name="Silicon Labs" >
    <DeviceInfo Name="EFR32MG1PxxxF256" Core="Cortex-M4" WorkRAMStartAddr="0x20000000" WorkRAMSize="0x00008000" >
      <FlashBankInfo StartAddr="0x00000000" Size="0x00040000" />
    </DeviceInfo>
    <DeviceInfo Name="EFR32MG21AxxxF1024" Core="Cortex-M33" WorkRAMStartAddr="0x20000000" WorkRAMSize="0x00018000" >
      <FlashBankInfo StartAddr="0x00000000" Size="0x00100000" />
      <FlashBankInfo StartAddr="0x0FE00000" Size="0x00000400" />
      <AliasInfo Name="EFR32MG21A010F1024IM32" />
      <AliasInfo Name="EFR32MG21A020F1024IM32" />
      <AliasInfo Name="EFR32MG21B010F1024IM32" />
      <AliasInfo Name="EFR32MG21B020F1024IM32" />
    </DeviceInfo>
    <DeviceInfo Name="EFR32MG21BxxxF512" Core="Cortex-M33" WorkRAMStartAddr="0x20000000" WorkRAMSize="0x00010000" >
      <FlashBankInfo StartAddr="0x00000000" Size="0x00080000" />
    </DeviceInfo>
  </VendorInfo >
</DeviceDatabase>
`

func (f *fakeCmd) DeviceDatabase(context.Context) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dbCalls++
	if f.dbErr != nil {
		return nil, f.dbErr
	}
	return []byte(testDeviceDB), nil
}

type run struct {
	serial string
	t      Target
	script []string
}

func (f *fakeCmd) Available() (string, error) {
	if f.missing {
		return "", fmt.Errorf("JLinkExe not found")
	}
	return "/fake/JLinkExe", nil
}

func (f *fakeCmd) Run(_ context.Context, serial string, t Target, script []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, run{serial, t, script})
	if f.err != nil {
		return f.out, f.err
	}
	if f.reply != nil {
		return f.reply(script), nil
	}
	return f.out, nil
}

func (f *fakeCmd) Start(_ context.Context, _ string, t Target, _ int, addr uint64) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, t)
	f.rttAddrs = append(f.rttAddrs, addr)
	return func() { f.mu.Lock(); f.stopped++; f.mu.Unlock() }, nil
}

func (f *fakeCmd) last() run {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs[len(f.runs)-1]
}

const connectOut = `SEGGER J-Link Commander V7.94e (Compiled Jun 1 2023)
DLL version V7.94e, compiled Jun 1 2023 11:11:21

Connecting to J-Link via USB...O.K.
Firmware: J-Link OB-nRF5340-NordicSemi compiled Jan  3 2023 17:15:45
Hardware version: V1.00
S/N: 683123456
VTref=3.300V
Connecting to target via SWD
Found SW-DP with ID 0x2BA01477
Cortex-M4 identified.
`

func sysfsTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mk := func(name, vid, pid, serial, product string) {
		d := filepath.Join(root, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for k, v := range map[string]string{"idVendor": vid, "idProduct": pid, "serial": serial, "product": product} {
			if err := os.WriteFile(filepath.Join(d, k), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("1-2", "1366", "1051", "000683123456", "J-Link OB")
	mk("1-3", "1915", "c00a", "PPK2FIXTURE1", "PPK2")                       // not SEGGER
	if err := os.MkdirAll(filepath.Join(root, "usb1"), 0o755); err != nil { // root hub without ids
		t.Fatal(err)
	}
	return root
}

func TestDiscoveryNeedsNoSeggerSoftware(t *testing.T) {
	p := NewWith(sysfsTree(t), &fakeCmd{missing: true})
	devs, err := p.ListDevices(context.Background())
	if err != nil || len(devs) != 1 {
		t.Fatalf("devs=%v err=%v", devs, err)
	}
	d := devs[0]
	if d.Id != "683123456" || d.Serial != "683123456" || d.Name != "J-Link OB" {
		t.Errorf("device: %+v", d)
	}
	if len(d.Capabilities) != 1 || d.Capabilities[0].Id != pluginv1.CapDebugProbe || d.Capabilities[0].Attributes["operations"] != "discovery-only" {
		t.Errorf("without the commander only discovery must be advertised: %+v", d.Capabilities)
	}
	info := p.Info()
	if len(info.RuntimeRequirements) != 1 || info.RuntimeRequirements[0].Satisfied {
		t.Errorf("runtime requirement must be reported unsatisfied: %+v", info.RuntimeRequirements)
	}
}

func TestCapabilitiesWithCommander(t *testing.T) {
	p := NewWith(sysfsTree(t), &fakeCmd{})
	devs, _ := p.ListDevices(context.Background())
	got := map[string]bool{}
	for _, c := range devs[0].Capabilities {
		got[c.Id] = true
	}
	for _, want := range []string{pluginv1.CapDebugProbe, pluginv1.CapMemoryAccess, pluginv1.CapFlashProgramming, pluginv1.CapRTT, pluginv1.CapLiveRawStream} {
		if !got[want] {
			t.Errorf("missing capability %s", want)
		}
	}
	if !p.Info().RuntimeRequirements[0].Satisfied {
		t.Error("requirement should be satisfied")
	}
}

func TestMethodDangerClassification(t *testing.T) {
	danger := map[string]pluginv1.Danger{}
	for _, m := range New().Info().Methods {
		danger[m.Capability+"."+m.Name] = m.Danger
	}
	for _, m := range []string{"DebugProbe.halt", "DebugProbe.resume", "DebugProbe.reset", "DebugProbe.read_registers", "MemoryAccess.write", "FlashProgramming.program",
		"FlashProgramming.backup", "FlashProgramming.erase", "FlashProgramming.restore"} {
		if danger[m] != pluginv1.Danger_DANGER_CONFIRM {
			t.Errorf("%s must require confirmation", m)
		}
	}
	for _, m := range []string{"DebugProbe.info", "DebugProbe.connect", "MemoryAccess.read", "FlashProgramming.info", "FlashProgramming.read", "FlashProgramming.verify"} {
		if danger[m] != pluginv1.Danger_DANGER_SAFE {
			t.Errorf("%s should be safe", m)
		}
	}
}

func invoke(t *testing.T, p *Plugin, capName, method string, args map[string]any) (map[string]any, error) {
	t.Helper()
	st, err := structpb.NewStruct(args)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := p.Invoke(context.Background(), &pluginv1.InvokeRequest{DeviceId: "683123456", Capability: capName, Method: method, Args: st})
	if err != nil {
		return nil, err
	}
	return resp.GetResult().AsMap(), nil
}

func TestInfoReportsProbeAndVTref(t *testing.T) {
	f := &fakeCmd{out: connectOut}
	res, err := invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "info", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res["vtref_v"] != 3.3 || res["serial"] != "683123456" || !strings.Contains(res["firmware"].(string), "J-Link OB") {
		t.Errorf("info: %+v", res)
	}
	if r := f.last(); r.t.Device != "" || strings.Join(r.script, ",") != "f,ShowEmuList USB" || r.serial != "683123456" {
		t.Errorf("info must not need a target: %+v", r)
	}
}

func TestConnectAndHarmlessOps(t *testing.T) {
	f := &fakeCmd{out: connectOut}
	p := NewWith(t.TempDir(), f)
	if _, err := invoke(t, p, "DebugProbe", "connect", nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no target must be InvalidArgument, got %v", err)
	}
	res, err := invoke(t, p, "DebugProbe", "connect", map[string]any{"target": "NRF52840_XXAA", "speed_khz": float64(1000)})
	if err != nil || res["core"] != "Cortex-M4" || res["ok"] != true || res["dp_id"] != "0x2BA01477" {
		t.Fatalf("connect: %+v err=%v", res, err)
	}
	if r := f.last(); r.t.Device != "nRF52840_xxAA" || r.t.SpeedKHz != 1000 {
		t.Errorf("target not passed: %+v", r.t)
	}
	if _, err := invoke(t, p, "DebugProbe", "reset", map[string]any{"target": "NRF52840_XXAA"}); err != nil {
		t.Fatal(err)
	}
	if got := f.last().script; strings.Join(got, ",") != "r,g,IsHalted" {
		t.Errorf("reset script %v", got)
	}
	if _, err := invoke(t, p, "DebugProbe", "reset", map[string]any{"target": "X", "run": false}); err != nil {
		t.Fatal(err)
	}
	if got := f.last().script; strings.Join(got, ",") != "r,IsHalted" {
		t.Errorf("reset run=false script %v", got)
	}
}

func TestOpenDeviceConfigIsUsedByInvoke(t *testing.T) {
	f := &fakeCmd{out: connectOut}
	p := NewWith(t.TempDir(), f)
	if err := p.OpenDevice(context.Background(), "683123456", map[string]any{"target": "NRF5340_XXAA_APP", "interface": "jtag"}); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, p, "DebugProbe", "halt", nil); err != nil {
		t.Fatal(err)
	}
	if r := f.last(); r.t.Device != "nRF5340_xxAA_APP" || r.t.Interface != "JTAG" {
		t.Errorf("%+v", r.t)
	}
	if err := p.OpenDevice(context.Background(), "x", map[string]any{"interface": "uart"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("bad interface: %v", err)
	}
}

func TestConnectFailureIsReported(t *testing.T) {
	// The probe answers, the target does not: not DEVICE_GONE (Unavailable is
	// reported by the core as a crashed plugin) but a target error.
	f := &fakeCmd{out: connectOut + "Cannot connect to target.\n"}
	_, err := invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "connect", map[string]any{"target": "NRF52840_XXAA"})
	if status.Code(err) != codes.Unknown || !strings.Contains(err.Error(), "Cannot connect to target") ||
		!strings.Contains(err.Error(), adiv5.ErrNoACK.Error()) || !strings.Contains(err.Error(), "VTref 3.300 V") {
		t.Fatalf("err=%v", err)
	}
	f.out = "Connecting to J-Link via USB...O.K.\nVTref=0.000V\nJ-Link: Error occurred: Could not connect to the target device.\n"
	_, err = invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "connect", map[string]any{"target": "EFR32MG21AXXXF1024"})
	if status.Code(err) != codes.Unknown || !strings.Contains(err.Error(), "looks unpowered") || !strings.Contains(err.Error(), "SWDIO/SWCLK") {
		t.Fatalf("err=%v", err)
	}
}

func TestCommanderTimeoutIsDeadlineExceeded(t *testing.T) {
	f := &fakeCmd{err: fmt.Errorf("JLinkExe %w after 1m0s", ErrTimeout)}
	_, err := invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "connect", map[string]any{"target": "X"})
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("err=%v", err)
	}
}

func TestMissingCommanderGivesInstallHint(t *testing.T) {
	_, err := invoke(t, NewWith(t.TempDir(), &fakeCmd{missing: true}), "DebugProbe", "connect", map[string]any{"target": "X"})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "JLinkExe") {
		t.Fatalf("err=%v", err)
	}
}

func TestReadMemory(t *testing.T) {
	f := &fakeCmd{out: "Connecting...\n20000000 = DE AD BE EF 00 11 22 33\n20000008 = 44 55\n"}
	res, err := invoke(t, NewWith(t.TempDir(), f), "MemoryAccess", "read",
		map[string]any{"target": "X", "address": "0x20000000", "length": float64(10)})
	if err != nil || res["hex"] != "deadbeef001122334455" {
		t.Fatalf("read: %+v err=%v", res, err)
	}
	if got := f.last().script[0]; got != "mem8 0x20000000 0xA" {
		t.Errorf("script %q", got)
	}
	if _, err := invoke(t, NewWith(t.TempDir(), f), "MemoryAccess", "read", map[string]any{"target": "X", "address": "0x0", "length": float64(1 << 21)}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("oversized read: %v", err)
	}
	f.out = "nothing useful\n"
	if _, err := invoke(t, NewWith(t.TempDir(), f), "MemoryAccess", "read", map[string]any{"target": "X", "address": "0x0", "length": float64(4)}); err == nil {
		t.Error("a short read must be an error, not silent zeros")
	}
}

func TestReadMemoryToPath(t *testing.T) {
	f := &fakeCmd{out: "20000000 = DE AD BE EF\n"}
	p, path := NewWith(t.TempDir(), f), filepath.Join(t.TempDir(), "mem.bin")
	args := map[string]any{"target": "X", "address": "0x20000000", "length": float64(4), "path": path}
	res, err := invoke(t, p, "MemoryAccess", "read", args)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || hex.EncodeToString(b) != "deadbeef" {
		t.Fatalf("file %x %v", b, err)
	}
	if res["path"] != path || res["sha256"] != sha([]byte{0xde, 0xad, 0xbe, 0xef}) || res["hex"] != "deadbeef" {
		t.Errorf("result %v", res)
	}
	runs := len(f.runs)
	if _, err := invoke(t, p, "MemoryAccess", "read", args); status.Code(err) != codes.InvalidArgument || len(f.runs) != runs {
		t.Errorf("an existing file must be refused before the probe is used: %v (runs %d -> %d)", err, runs, len(f.runs))
	}
	args["overwrite"] = true
	if _, err := invoke(t, p, "MemoryAccess", "read", args); err != nil {
		t.Errorf("overwrite: %v", err)
	}

	var line strings.Builder
	line.WriteString("20000000 =")
	for range maxFlashInline + 1 {
		line.WriteString(" AB")
	}
	f.out = line.String() + "\n"
	big := filepath.Join(t.TempDir(), "big.bin")
	res, err = invoke(t, p, "MemoryAccess", "read", map[string]any{"target": "X", "address": "0x20000000", "length": float64(maxFlashInline + 1), "path": big})
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(big); err != nil || st.Size() != maxFlashInline+1 || res["hex"] != nil {
		t.Errorf("a large read to a file must not be inlined: %v %v", res["hex"] != nil, err)
	}
}

// commanderMem8 answers mem8 commands like J-Link Commander V9.24a: 16 bytes
// per line, and no dump but a complaint for more than 0x10000 bytes.
func commanderMem8(mem func(addr uint64) byte) func([]string) string {
	return func(script []string) string {
		var b strings.Builder
		b.WriteString(connectOut)
		for _, cmd := range script {
			var addr, n uint64
			if _, err := fmt.Sscanf(cmd, "mem8 0x%X 0x%X", &addr, &n); err != nil {
				continue
			}
			if n > 0x10000 {
				b.WriteString("NumBytes should be <= 0x10000\n")
				continue
			}
			for off := uint64(0); off < n; off += 16 {
				fmt.Fprintf(&b, "%08X =", addr+off)
				for i := off; i < min(off+16, n); i++ {
					fmt.Fprintf(&b, " %02X", mem(addr+i))
				}
				b.WriteString("\n")
			}
		}
		return b.String()
	}
}

func TestMemoryReadOver64KiBIsChunked(t *testing.T) {
	mem := func(a uint64) byte { return byte(a*7 + a>>9) }
	f := &fakeCmd{reply: commanderMem8(mem)}
	p := NewWith(t.TempDir(), f)
	const n = 96 * 1024
	path := filepath.Join(t.TempDir(), "flash.bin")
	res, err := invoke(t, p, "MemoryAccess", "read", map[string]any{"target": "X", "address": "0x08000000", "length": float64(n), "path": path})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || len(b) != n {
		t.Fatalf("file: %d bytes, %v", len(b), err)
	}
	for i, v := range b {
		if v != mem(0x08000000+uint64(i)) {
			t.Fatalf("byte %d = %02x, want %02x", i, v, mem(0x08000000+uint64(i)))
		}
	}
	if res["sha256"] != sha(b) {
		t.Errorf("sha256 %v", res["sha256"])
	}
	if r := f.last(); len(r.script) != 2 {
		t.Errorf("one session with two mem8 commands expected: %v", r.script)
	}
}

func TestMemReadScriptChunksAt64KiB(t *testing.T) {
	got := memReadScript(0x08000000, 0x17C00)
	want := []string{"mem8 0x8000000 0x10000", "mem8 0x8010000 0x7C00"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := memReadScript(0x20000000, 0x10000); len(got) != 1 {
		t.Errorf("64 KiB needs one command: %v", got)
	}
}

func TestParseMemAtChecksContinuity(t *testing.T) {
	b, err := parseMemAt("20000000 = 01 02 03 04\n20000004 = 05 06\n", 0x20000000, 6)
	if err != nil || fmt.Sprintf("%x", b) != "010203040506" {
		t.Fatalf("%x %v", b, err)
	}
	if _, err := parseMemAt("20000000 = 01 02 03 04\n20000008 = 05 06\n", 0x20000000, 6); err == nil {
		t.Error("a gap in the dump was stitched over")
	}
	_, err = parseMemAt("J-Link>mem8 0x8000000 0x17C00\nNumBytes should be <= 0x10000\n", 0x08000000, 0x17C00)
	if err == nil || !strings.Contains(err.Error(), "NumBytes should be <= 0x10000") {
		t.Errorf("the Commander complaint must be reported: %v", err)
	}
}

func TestWriteMemoryScript(t *testing.T) {
	got := writeScript(0x20000002, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	// 0x20000004 is word-aligned: bytes 3..6 form one word, the unaligned head and tail go byte by byte.
	want := []string{"w1 0x20000002 0x01", "w1 0x20000003 0x02", "w4 0x20000004 0x06050403", "w1 0x20000008 0x07", "w1 0x20000009 0x08"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	f := &fakeCmd{out: connectOut}
	res, err := invoke(t, NewWith(t.TempDir(), f), "MemoryAccess", "write", map[string]any{"target": "X", "address": "0x20000000", "data": "00112233"})
	if err != nil || res["written"] != 4.0 {
		t.Fatalf("%v %v", res, err)
	}
	if _, err := invoke(t, NewWith(t.TempDir(), f), "MemoryAccess", "write", map[string]any{"target": "X", "address": "0x0", "data": "zz"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("bad hex: %v", err)
	}
}

const regsOut = "PC = 000010D4, CycleCnt = 00000000\nR0 = 00000001, R1 = 20000400, R13(SP) = 20001000\nXPSR = 61000000\n"

// regsReply plays Commander for read_registers: the IsHalted-only probe
// session reports startHalted; the read session reports halted after "h" and
// running after "g".
func regsReply(startHalted bool) func([]string) string {
	state := func(h bool) string {
		if h {
			return "CPU is halted (PC = 0x000010D4).\n"
		}
		return "CPU is not halted.\n"
	}
	return func(script []string) string {
		h, out := startHalted, ""
		for _, c := range script {
			switch c {
			case "h":
				h = true
			case "g":
				h = false
			case "regs":
				out += regsOut
			case "IsHalted":
				out += state(h)
			}
		}
		return out
	}
}

func TestRegistersRestoreRunState(t *testing.T) {
	f := &fakeCmd{reply: regsReply(false)}
	res, err := invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "read_registers", map[string]any{"target": "X"})
	if err != nil {
		t.Fatal(err)
	}
	regs := res["registers"].(map[string]any)
	if regs["PC"] != "000010D4" || regs["R13(SP)"] != "20001000" || regs["XPSR"] != "61000000" {
		t.Errorf("regs: %v", regs)
	}
	if res["was_halted"] != false || res["halted"] != false || res["resumed"] != true || res["warning"] != nil {
		t.Errorf("a running core must be resumed after the read: %v", res)
	}
	if got := strings.Join(f.last().script, ","); got != "h,IsHalted,regs,g,IsHalted" {
		t.Errorf("script %q", got)
	}

	f = &fakeCmd{reply: regsReply(true)}
	res, err = invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "read_registers", map[string]any{"target": "X"})
	if err != nil {
		t.Fatal(err)
	}
	if res["was_halted"] != true || res["halted"] != true || res["resumed"] != false {
		t.Errorf("a halted core must stay halted: %v", res)
	}
	if got := strings.Join(f.last().script, ","); got != "regs,IsHalted" {
		t.Errorf("a halted core needs no h/g: %q", got)
	}

	f = &fakeCmd{reply: func(script []string) string {
		if len(script) == 1 {
			return "CPU is not halted.\n"
		}
		return "CPU is not halted.\n" + regsOut
	}}
	if _, err := invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "read_registers", map[string]any{"target": "X"}); status.Code(err) != codes.Unknown {
		t.Errorf("registers read from a core that did not halt: %v", err)
	}
}

func TestResumeReportsPriorState(t *testing.T) {
	f := &fakeCmd{out: "CPU is not halted.\nCPU is not halted.\n"}
	res, err := invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "resume", map[string]any{"target": "X"})
	if err != nil {
		t.Fatal(err)
	}
	if res["was_halted"] != false || res["halted"] != false || res["note"] == nil {
		t.Errorf("resume of a running core: %v", res)
	}
	if got := strings.Join(f.last().script, ","); got != "IsHalted,g,IsHalted" {
		t.Errorf("script %q", got)
	}
	f.out = "CPU is halted (PC = 0x000010D4).\nCPU is not halted.\n"
	if res, err = invoke(t, NewWith(t.TempDir(), f), "DebugProbe", "resume", map[string]any{"target": "X"}); err != nil || res["was_halted"] != true || res["note"] != nil {
		t.Errorf("resume of a halted core: %v %v", res, err)
	}
}

func TestParseEmuList(t *testing.T) {
	ps := parseEmuList("J-Link[0]: Connection: USB, Serial number: 000683123456, ProductName: J-Link OB-nRF5340-NordicSemi\nJ-Link[1]: Connection: USB, Serial number: 260100000, ProductName: J-Link PRO\n")
	if len(ps) != 2 || ps[0].Serial != "683123456" || ps[1].Product != "J-Link PRO" {
		t.Errorf("%+v", ps)
	}
}

func TestEmuListUsedWhenNoSysfs(t *testing.T) {
	f := &fakeCmd{out: "J-Link[0]: Connection: USB, Serial number: 683123456, ProductName: J-Link OB\n"}
	devs, _ := NewWith(filepath.Join(t.TempDir(), "absent"), f).ListDevices(context.Background())
	if len(devs) != 1 || devs[0].Id != "683123456" {
		t.Fatalf("%+v", devs)
	}
}

func TestExecCommanderArgsAndScript(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "JLinkExe")
	// A stand-in for JLinkExe: records its arguments and the command file.
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + dir + "/args\nwhile [ $# -gt 0 ]; do [ \"$1\" = -CommandFile ] && cp \"$2\" " + dir + "/cmds; shift; done\necho 'SEGGER J-Link Commander V7.82c (Compiled Nov 16 2022)'\necho 'Cortex-M4 identified.'\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &ExecCommander{Exe: exe}
	out, err := c.Run(context.Background(), "683123456", Target{Device: "NRF52840_XXAA", SpeedKHz: 2000}, []string{"h", "mem8 0x0 4"})
	if err != nil || !strings.Contains(out, "Cortex-M4 identified") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	args, _ := os.ReadFile(dir + "/args")
	for _, want := range []string{"-USB\n683123456", "-Device\nNRF52840_XXAA", "-If\nSWD", "-Speed\n2000", "-AutoConnect\n1", "-ExitOnError\n1"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("args lack %q:\n%s", want, args)
		}
	}
	cmds, _ := os.ReadFile(dir + "/cmds")
	// HideDeviceSelection opens the probe, so it must not come first.
	if string(cmds) != "exec DisableAutoUpdateFW\nexec SuppressInfoUpdateFW\nexec HideDeviceSelection = 1\nh\nmem8 0x0 4\nexit\n" {
		t.Errorf("command file %q", cmds)
	}
	if _, err := (&ExecCommander{Exe: filepath.Join(dir, "missing")}).find(); err != nil {
		// Falls back to PATH/well-known locations; only an error when none exist.
		if !strings.Contains(err.Error(), ExeEnv) {
			t.Errorf("hint should mention %s: %v", ExeEnv, err)
		}
	}
}

// An RTT session opens the probe before it reads its input: the guard must be
// in the command file, which must not end the session.
func TestRTTSessionStartsWithTheGuard(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "JLinkExe")
	script := "#!/bin/sh\necho 'SEGGER J-Link Commander V9.24a (Compiled Mar  5 2026)'\nusb=\nwhile [ $# -gt 0 ]; do [ \"$1\" = -USB ] && usb=1; [ \"$1\" = -CommandFile ] && file=$2; shift; done\n" +
		"[ -n \"$usb\" ] || exit 0\ncp \"$file\" " + dir + "/cmds\necho \"$file\" > " + dir + "/name\ncat > " + dir + "/input\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	stop, err := (&ExecCommander{Exe: exe}).Start(context.Background(), "683123456", Target{Device: "NRF52840_XXAA"}, 19021, 0x20000000)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	cmds, _ := os.ReadFile(dir + "/cmds")
	if string(cmds) != "exec DisableAutoUpdateFW\nexec SuppressInfoUpdateFW\nexec HideDeviceSelection = 1\n" {
		t.Errorf("command file %q", cmds)
	}
	if in, _ := os.ReadFile(dir + "/input"); string(in) != "exec SetRTTAddr 0x20000000\nexit\n" {
		t.Errorf("input %q", in)
	}
	name, _ := os.ReadFile(dir + "/name")
	if _, err := os.Stat(strings.TrimSpace(string(name))); len(name) == 0 || !os.IsNotExist(err) {
		t.Errorf("command file %q left behind: %v", name, err)
	}
}

// Before V7.82c the Commander may open the probe before it takes the command
// not to update it; only the user can accept that.
func TestOldCommanderNeverSeesAProbe(t *testing.T) {
	for banner, ok := range map[string]bool{
		"SEGGER J-Link Commander V7.58b (Compiled Nov 16 2021)": false,
		"SEGGER J-Link Commander V7.82b (Compiled Nov  4 2022)": false,
		"SEGGER J-Link Commander V7.82 (Compiled Oct 13 2022)":  false,
		"SEGGER J-Link Commander V6.98e (Compiled Mar 29 2021)": false,
		"something else": false,
		"SEGGER J-Link Commander V7.84 (Compiled Dec 23 2022)": true,
		"SEGGER J-Link Commander V8.10 (Compiled Sep 26 2024)": true,
	} {
		dir := t.TempDir()
		exe := filepath.Join(dir, "JLinkExe")
		if err := os.WriteFile(exe, []byte("#!/bin/sh\necho '"+banner+"'\nfor a; do [ \"$a\" = -USB ] && touch "+dir+"/probe; done\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := (&ExecCommander{Exe: exe}).Run(context.Background(), "1", Target{}, []string{"hwinfo"})
		_, statErr := os.Stat(dir + "/probe")
		if (err == nil) != ok || (statErr == nil) != ok {
			t.Errorf("%s: err %v, probe used %v", banner, err, statErr == nil)
		}
		if ok {
			continue
		}
		if err != nil && (!strings.Contains(err.Error(), "V7.82c") || !strings.Contains(err.Error(), UpdateEnv+"=1")) {
			t.Errorf("%s: %v", banner, err)
		}
		for v, accepted := range map[string]bool{"0": false, "1": true} {
			t.Setenv(UpdateEnv, v)
			if _, err := (&ExecCommander{Exe: exe}).Run(context.Background(), "1", Target{}, []string{"hwinfo"}); (err == nil) != accepted {
				t.Errorf("%s with %s=%s: %v", banner, UpdateEnv, v, err)
			}
		}
		t.Setenv(UpdateEnv, "")
	}
}

func TestExecCommanderTimeout(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "JLinkExe")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := (&ExecCommander{Exe: exe, Timeout: 300 * time.Millisecond}).Run(context.Background(), "1", Target{}, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err=%v", err)
	}
}

// rttServer plays the J-Link RTT telnet port.
func rttServer(t *testing.T, chunks []string, gap time.Duration) (port int, closeConn func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testutil.CheckError(t, l.Close()) })
	done := make(chan struct{})
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { testutil.CheckError(t, c.Close()) }()
		for _, ch := range chunks {
			time.Sleep(gap)
			_, _ = c.Write([]byte(ch))
		}
		<-done
	}()
	return l.Addr().(*net.TCPAddr).Port, func() { close(done) }
}

func runRTT(t *testing.T, f *fakeCmd, cfg map[string]any, dur time.Duration) ([]*pluginv1.Event, *pluginv1.StopCaptureResponse) {
	t.Helper()
	p := NewWith(t.TempDir(), f)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := pluginsdk.NewTestSink(64)
	cap, start, err := p.StartCapture(ctx, pluginsdk.CaptureRequest{DeviceID: "683123456", Config: cfg, Clock: pluginsdk.NewClock(1_000)}, sink)
	if err != nil {
		t.Fatal(err)
	}
	if len(start.Streams) != 1 || start.Streams[0].Kind != "log" {
		t.Errorf("streams: %+v", start.Streams)
	}
	time.Sleep(dur)
	cancel()
	if err := cap.Wait(); err != nil {
		t.Fatalf("wait: %v", err)
	}
	return sink.Drain(), cap.Result()
}

func TestRTTLinesBecomeLogEvents(t *testing.T) {
	port, done := rttServer(t, []string{
		"SEGGER J-Link V7.94e - Real time terminal output\r\nSEGGER J-Link (unknown) V1.0, SN=900000002\r\nProcess: JLinkExe\r\n",
		"radio_tx_",
		"start\r\n\x1b[1;31m<err> app: tx failed\x1b[0m\r\n<wrn> low battery\r\n",
	}, 80*time.Millisecond)
	defer done()
	f := &fakeCmd{}
	evs, res := runRTT(t, f, map[string]any{"rtt_port": float64(port), "target": "NRF52840_XXAA"}, 700*time.Millisecond)

	var app []*pluginv1.Log
	var times []int64
	for _, e := range evs {
		l := e.GetLog()
		if l == nil {
			t.Fatalf("unexpected payload %T", e.GetPayload())
		}
		if l.Source == LogSource {
			app = append(app, l)
			times = append(times, e.TimestampNs)
		}
	}
	if len(app) != 3 {
		t.Fatalf("want 3 target lines (banner excluded), got %d of %d events: %+v", len(app), len(evs), evs)
	}
	if app[0].Attributes["channel"] != "0" {
		t.Errorf("RTT lines must carry their channel: %+v", app[0].Attributes)
	}
	if app[0].Message != "radio_tx_start" || app[0].Level != "info" {
		t.Errorf("a line split across reads must be reassembled: %+v", app[0])
	}
	if app[1].Level != "error" || app[1].Message != "<err> app: tx failed" || app[2].Level != "warn" {
		t.Errorf("levels/ANSI: %+v %+v", app[1], app[2])
	}
	for i := 1; i < len(times); i++ {
		if times[i] < times[i-1] {
			t.Errorf("timestamps not monotonic: %v", times)
		}
	}
	if times[0] < 1_000 {
		t.Errorf("timestamps must be on the session timeline (>= anchor): %v", times)
	}
	if res.Clock == nil || !res.Clock.ErrorMinBounded || res.Clock.ErrorMaxBounded || res.Clock.ErrorMinNs != 0 {
		t.Errorf("RTT clock must be [0, +inf): %+v", res.Clock)
	}
	if res.Stats.Events != uint64(len(evs)) {
		t.Errorf("stats %d vs events %d", res.Stats.Events, len(evs))
	}
	if len(f.started) != 1 || f.started[0].Device != "nRF52840_xxAA" || f.stopped != 1 {
		t.Errorf("commander must be launched once and stopped: started=%v stopped=%d", f.started, f.stopped)
	}
}

func TestRTTControlBlockAddressIsPassedToCommander(t *testing.T) {
	port, done := rttServer(t, []string{"x\n"}, 20*time.Millisecond)
	defer done()
	f := &fakeCmd{}
	runRTT(t, f, map[string]any{"rtt_port": float64(port), "target": "NRF52840_XXAA", "rtt_address": "0x20038000"}, 300*time.Millisecond)
	if len(f.rttAddrs) != 1 || f.rttAddrs[0] != 0x20038000 {
		t.Fatalf("rtt_address not passed on: %v", f.rttAddrs)
	}
	f2 := &fakeCmd{}
	runRTT(t, f2, map[string]any{"rtt_port": float64(port), "target": "NRF52840_XXAA"}, 200*time.Millisecond)
	if len(f2.rttAddrs) != 1 || f2.rttAddrs[0] != 0 {
		t.Fatalf("without rtt_address the J-Link software searches itself: %v", f2.rttAddrs)
	}
}

func TestRTTAttachWithoutLaunch(t *testing.T) {
	port, done := rttServer(t, []string{"hello\n"}, 20*time.Millisecond)
	defer done()
	f := &fakeCmd{missing: true} // no commander needed when another J-Link program serves RTT
	evs, _ := runRTT(t, f, map[string]any{"rtt_port": float64(port), "rtt_launch": false}, 300*time.Millisecond)
	if len(evs) != 1 || evs[0].GetLog().Message != "hello" {
		t.Fatalf("%+v", evs)
	}
	if len(f.started) != 0 {
		t.Error("commander must not be launched")
	}
}

func TestRTTNotReachable(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	port := l.Addr().(*net.TCPAddr).Port
	testutil.CheckError(t, l.Close())
	f := &fakeCmd{}
	p := NewWith(t.TempDir(), f)
	_, _, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{DeviceID: "1", Clock: pluginsdk.NewClock(0),
		Config: map[string]any{"rtt_port": float64(port), "target": "X", "rtt_connect_timeout_ms": float64(300)}}, pluginsdk.NewTestSink(4))
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("err=%v", err)
	}
	if f.stopped != 1 {
		t.Error("a launched commander must be stopped when RTT never comes up")
	}
}

func TestRTTConfigValidation(t *testing.T) {
	p := NewWith(t.TempDir(), &fakeCmd{})
	for name, cfg := range map[string]map[string]any{
		"launch without target": {},
		"bad port":              {"target": "X", "rtt_port": float64(70000)},
	} {
		if _, _, err := p.StartCapture(context.Background(), pluginsdk.CaptureRequest{DeviceID: "1", Config: cfg, Clock: pluginsdk.NewClock(0)}, pluginsdk.NewTestSink(4)); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := NewWith(t.TempDir(), &fakeCmd{missing: true}).StartCapture(context.Background(),
		pluginsdk.CaptureRequest{DeviceID: "1", Config: map[string]any{"target": "X"}, Clock: pluginsdk.NewClock(0)}, pluginsdk.NewTestSink(4)); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("missing commander: %v", err)
	}
}

func TestLaunchArgsEnableRTT(t *testing.T) {
	a := strings.Join(append(Target{Device: "X", Interface: "JTAG"}.args("5"), "-RTTTelnetPort", "19021"), " ")
	for _, want := range []string{"-USB 5", "-If JTAG", "-Device X", "-RTTTelnetPort 19021"} {
		if !strings.Contains(a, want) {
			t.Errorf("%q lacks %q", a, want)
		}
	}
}

func TestTargetAcceptsCJTAG(t *testing.T) {
	tg, err := target(map[string]any{"interface": "cjtag", "target": "CC2652P1F"})
	if err != nil {
		t.Fatal(err)
	}
	if tg.Interface != "cJTAG" {
		t.Fatalf("interface = %q, want cJTAG", tg.Interface)
	}
	a := strings.Join(tg.args("20781318"), " ")
	if !strings.Contains(a, "-If cJTAG") {
		t.Fatalf("args %q lack -If cJTAG", a)
	}
	if _, err := target(map[string]any{"interface": "ICSP"}); err == nil {
		t.Fatal("ICSP accepted")
	}
}

func TestConnectLogKeepsConnectionLines(t *testing.T) {
	out := "SEGGER J-Link Commander\nVTref=3.324V\nDevice \"CC2652R1F\" selected.\nConnecting to target via cJTAG\nICEPick found\nCannot connect to target.\nJ-Link>IsHalted\nTarget connection not established yet but required for command.\n"
	got := fmt.Sprint(connectLog(out))
	for _, want := range []string{"VTref=3.324V", "via cJTAG", "ICEPick found", "Cannot connect to target."} {
		if !strings.Contains(got, want) {
			t.Fatalf("connectLog %q lacks %q", got, want)
		}
	}
}
