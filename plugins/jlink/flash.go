package jlink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/cortexm"
	"github.com/faronov/hwlab/internal/flashbackup"
	"github.com/faronov/hwlab/internal/ownedtemp"
	"github.com/faronov/hwlab/internal/progarg"
)

// FlashProgramming over J-Link Commander. Reads use savebin on a halted core
// (a running firmware writing its NVM would make two reads differ) and put
// the target back in the state it had. Every modifying call needs, like the
// other probe plugins: allow_flash (+ allow_erase / allow_chip_erase) in the
// device configuration (never from call args), a confirmation token, and a
// verified full backup whose bytes still match the affected sectors. Writes
// go through SEGGER's flash loader (loadbin) and are always read back.

// Confirmation tokens for destructive calls (the same as stlink, telink...).
const (
	tokProgram   = "program-flash"
	tokRestore   = "restore-flash"
	tokEraseReg  = "erase-flash-region"
	tokEraseChip = "erase-entire-chip"
)

const (
	maxFlashInline = 4096
	maxFlashFile   = 16 << 20
	backupFormat   = "hwlab-jlink-flash-backup/1"
)

// manifest describes a backup. It holds no firmware bytes.
type manifest struct {
	Format      string  `json:"format"`
	CreatedUTC  string  `json:"created_utc"`
	File        string  `json:"file"`
	SizeBytes   int     `json:"size_bytes"`
	SHA256      string  `json:"sha256"`
	SecondRead  string  `json:"second_read_sha256"`
	Device      string  `json:"device"`
	FlashBase   string  `json:"flash_base"`
	ReadSeconds float64 `json:"read_seconds"`
	Halted      bool    `json:"halted_during_read"`
	FlashJEDEC  string  `json:"flash_jedec_id,omitempty"` // PHY62xx SPI flash
	ProbeSerial string  `json:"probe_serial,omitempty"`   // local artifact only
	flashbackup.Meta
}

func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func hexAddr(v uint64) string { return fmt.Sprintf("0x%08X", v) }

func argErr(format string, a ...any) error {
	return status.Errorf(codes.InvalidArgument, format, a...)
}

func denied(format string, a ...any) error {
	return status.Errorf(codes.PermissionDenied, format, a...)
}

func strArg(args map[string]any, key string) (string, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return "", nil
	}
	s, isStr := v.(string)
	if !isStr {
		return "", argErr("%s: want a string", key)
	}
	return strings.TrimSpace(s), nil
}

func boolArg(args map[string]any, key string, def bool) (bool, error) {
	v, ok := args[key]
	if !ok || v == nil {
		return def, nil
	}
	b, isBool := v.(bool)
	if !isBool {
		return false, argErr("%s: want true or false", key)
	}
	return b, nil
}

func tokenIs(args map[string]any, key, want, why string) error {
	got, err := strArg(args, key)
	if err != nil {
		return err
	}
	if got != want {
		return denied("%s: pass %s=%q", why, key, want)
	}
	return nil
}

// perm reads a permission from the device configuration given to OpenDevice.
// Call args are merged over that configuration for everything else, so
// permissions must never be taken from them.
func (p *Plugin) perm(id, key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, _ := p.cfg[id][key].(bool)
	return v
}

func (p *Plugin) needFlash(id string, args map[string]any, erase bool) error {
	if err := p.needPerm(id, args, "allow_flash", "flash modification"); err != nil {
		return err
	}
	if erase {
		return p.needPerm(id, args, "allow_erase", "erasing flash")
	}
	return nil
}

// needPerm refuses what unless the device configuration grants key, and says
// how to grant it. args are the merged call arguments: key in them only
// means the caller passed it as a call argument.
func (p *Plugin) needPerm(id string, args map[string]any, key, what string) error {
	if p.perm(id, key) {
		return nil
	}
	hint := ""
	if v, _ := args[key].(bool); v {
		hint = key + " was passed as a call argument, where it is ignored; "
	}
	return denied("%s needs %s=true in the device configuration (%sMCP target_op: \"config\": {\"%s\": true} with confirm: true; "+
		"CLI: --config %s=true --yes). Call arguments never grant it.", what, key, hint, key, key)
}

func defaultBackupDir() string {
	if h := os.Getenv("HWLAB_HOME"); h != "" {
		return filepath.Join(h, "artifacts", "jlink-flash")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hwlab", "artifacts", "jlink-flash")
}

// flashTimeout gives a long commander session time in proportion to the bytes
// it moves (about 1 s per 8 KiB on top of a minute; reads at 4 MHz SWD run at
// several hundred KiB/s, flash programming much slower).
func flashTimeout(ctx context.Context, bytes uint64) context.Context {
	return WithTimeout(ctx, time.Minute+time.Duration(bytes/8192)*time.Second)
}

// ---- geometry ----

// geom is the flash layout of the target, from SEGGER's device list unless
// the device configuration overrides it.
type geom struct {
	t            Target
	res          Resolution
	banks        []FlashBank // every bank SEGGER lists (plus a configured one)
	base, size   uint64
	sector       uint64 // 0 = unknown
	sizeSource   string
	sectorSource string
}

var (
	reEFR32S2 = regexp.MustCompile(`^(EFR32|MGM2|BGM2|FGM2)[A-Z]{0,2}2\d`)
	reEFR32S1 = regexp.MustCompile(`^(EFR32|MGM1|BGM1)[A-Z]{0,2}1\d?[A-Z]`)
)

// knownSector returns the erase granularity for families whose datasheets
// give one uniform page size. SEGGER's device list does not export it.
func knownSector(name string) (uint64, string) {
	n := strings.ToUpper(name)
	switch {
	case reEFR32S2.MatchString(n):
		return 8 << 10, "Silicon Labs Series 2 (xG2x): 8 KiB flash pages"
	case reEFR32S1.MatchString(n):
		return 2 << 10, "Silicon Labs Series 1 (xG1x): 2 KiB flash pages"
	case strings.HasPrefix(n, "NRF52"), strings.HasPrefix(n, "NRF53"), strings.HasPrefix(n, "NRF91"):
		return 4 << 10, "Nordic nRF52/nRF53/nRF91: 4 KiB flash pages"
	case strings.HasPrefix(n, "NRF51"):
		return 1 << 10, "Nordic nRF51: 1 KiB flash pages"
	}
	return 0, ""
}

// flashGeom resolves the target and its flash layout. For calls that modify
// flash (modify=true) the geometry overrides are taken from the device
// configuration only: a wrong sector size in call args could make SEGGER's
// loader erase bytes hwlab neither preserves nor checks against the backup.
func (p *Plugin) flashGeom(ctx context.Context, id string, args map[string]any, modify bool) (*geom, error) {
	t, err := target(args)
	if err != nil {
		return nil, argErr("%v", err)
	}
	if t.Device == "" {
		return nil, argErr(`no target device: pass "target" (a SEGGER device name such as EFR32MG21AXXXF1024 or NRF52840_XXAA) in the device config`)
	}
	t, r, err := p.resolveTarget(ctx, t)
	if err != nil {
		return nil, err
	}
	g := &geom{t: t, res: r, banks: append([]FlashBank(nil), r.Entry.Banks...), sizeSource: "SEGGER device list (ExpDevListXML)"}
	// The main flash is the first bank of at least 4 KiB: SEGGER lists small
	// configuration banks first for some parts (nRF5340: UICR at 0xFF8000).
	for _, b := range g.banks {
		if b.Size >= 4<<10 {
			g.base, g.size = b.Base, b.Size
			break
		}
	}
	if g.size == 0 && len(g.banks) > 0 {
		g.base, g.size = g.banks[0].Base, g.banks[0].Size
	}
	src := args
	if modify {
		p.mu.Lock()
		src = map[string]any{}
		for _, k := range []string{"flash_base", "flash_size", "flash_sector_bytes"} {
			if v, ok := p.cfg[id][k]; ok {
				src[k] = v
			}
		}
		p.mu.Unlock()
		for _, k := range []string{"flash_base", "flash_size", "flash_sector_bytes"} {
			if v, inArgs := args[k]; inArgs && !reflect.DeepEqual(v, src[k]) {
				return nil, argErr("%s: for erase/program/restore the flash geometry comes from the device configuration only", k)
			}
		}
	}
	_, hasBase := src["flash_base"]
	_, hasSize := src["flash_size"]
	if hasBase || hasSize {
		if !hasBase || !hasSize {
			return nil, argErr("flash_base and flash_size go together")
		}
		b, err1 := toAddr(src["flash_base"])
		s, err2 := toAddr(src["flash_size"])
		if err1 != nil || err2 != nil || s == 0 || s > 1<<30 {
			return nil, argErr("flash_base/flash_size: want numbers or strings like \"0x0\" and \"0x100000\"")
		}
		g.base, g.size, g.sizeSource = b, s, "device configuration (flash_base, flash_size)"
		g.banks = append([]FlashBank{{Base: b, Size: s}}, g.banks...)
	}
	if g.size == 0 {
		return nil, status.Errorf(codes.FailedPrecondition,
			"UNSUPPORTED_BY_ATTACHED_HW: SEGGER's device list has no flash for %q (a generic core name?): pass the exact device name or flash_base/flash_size in the device configuration", t.Device)
	}
	g.sector, g.sectorSource = knownSector(t.Device)
	if v, ok := src["flash_sector_bytes"]; ok {
		n, err := toAddr(v)
		if err != nil || n == 0 || n&(n-1) != 0 || n > 1<<20 {
			return nil, argErr("flash_sector_bytes %v: want a power of two", v)
		}
		g.sector, g.sectorSource = n, "device configuration (flash_sector_bytes)"
	}
	if g.sector != 0 && (g.base%g.sector != 0 || g.size%g.sector != 0) {
		return nil, status.Errorf(codes.FailedPrecondition, "flash %s+0x%X is not a whole number of %d-byte sectors", hexAddr(g.base), g.size, g.sector)
	}
	return g, nil
}

// inBank reports whether [addr, addr+n) lies inside one flash bank.
func (g *geom) inBank(addr, n uint64) bool {
	for _, b := range g.banks {
		if addr >= b.Base && addr+n <= b.Base+b.Size && addr+n >= addr {
			return true
		}
	}
	return false
}

func (g *geom) inMain(addr, n uint64) bool {
	return addr >= g.base && addr+n <= g.base+g.size && addr+n >= addr
}

// needSectors refuses a modification when the erase granularity is unknown:
// SEGGER's loader would erase whole sectors that hwlab could not preserve or
// check against the backup.
func (g *geom) needSectors() error {
	if g.sector == 0 {
		return status.Errorf(codes.FailedPrecondition,
			"the flash sector size of %s is not known to hwlab: set flash_sector_bytes in the device configuration (from the datasheet) to modify its flash", g.t.Device)
	}
	return nil
}

// cover widens [addr, addr+n) to whole sectors.
func (g *geom) cover(addr, n uint64) (uint64, uint64) {
	lo := addr - (addr-g.base)%g.sector
	hi := addr + n
	if r := (hi - g.base) % g.sector; r != 0 {
		hi += g.sector - r
	}
	return lo, hi - lo
}

func (g *geom) mark(res map[string]any) map[string]any {
	res["target"] = g.t.Device
	if !strings.EqualFold(g.res.Input, g.t.Device) {
		res["target_requested"] = g.res.Input
		res["target_resolution"] = g.res.How
	}
	return res
}

// ---- commander sessions ----

// state reports whether the core is halted now, in its own short session.
func (p *Plugin) state(ctx context.Context, id string, t Target) (bool, error) {
	out, err := p.run(ctx, id, t, []string{"IsHalted"})
	if err != nil {
		return false, err
	}
	h, ok := firstHaltState(out)
	if !ok {
		return false, status.Errorf(codes.Internal, "J-Link: no CPU state in the IsHalted output: %v; connect log: %v", tail(out, 3), connectLog(out))
	}
	return h, nil
}

type span struct {
	addr, n uint64
}

// readSpans saves every span with savebin in one commander session. With
// halt the core is halted first and resumed afterwards when it was running.
func (p *Plugin) readSpans(ctx context.Context, id string, t Target, spans []span, halt bool) (data [][]byte, info map[string]any, err error) {
	wasHalted, err := p.state(ctx, id, t)
	if err != nil {
		return nil, nil, err
	}
	dir, err := ownedtemp.New("hwlab-jlink-read-")
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	var script []string
	resume := halt && !wasHalted
	if resume {
		script = append(script, "h", "IsHalted")
	}
	files := make([]string, len(spans))
	var total uint64
	for i, s := range spans {
		files[i] = dir.File(fmt.Sprintf("read%d.bin", i))
		script = append(script, fmt.Sprintf("savebin %q 0x%X 0x%X", files[i], s.addr, s.n))
		total += s.n
	}
	if resume {
		script = append(script, "g", "IsHalted")
	}
	out, err := p.run(flashTimeout(ctx, total), id, t, script)
	if err != nil {
		return nil, nil, err
	}
	if resume {
		if h, ok := firstHaltState(out); !ok || !h {
			return nil, nil, status.Errorf(codes.Unknown, "J-Link: %v before the flash read; nothing was read", cortexm.ErrNotHalted)
		}
	}
	if f := cmdFailure(out); f != "" {
		return nil, nil, status.Errorf(codes.Internal, "J-Link: flash read failed: %s", f)
	}
	for i, s := range spans {
		b, err := os.ReadFile(files[i])
		if err != nil || uint64(len(b)) != s.n {
			return nil, nil, status.Errorf(codes.Internal, "J-Link: savebin 0x%X+0x%X returned %d bytes: %v", s.addr, s.n, len(b), tail(out, 3))
		}
		data = append(data, b)
	}
	final, _, _ := haltState(out)
	info = map[string]any{"was_halted": wasHalted, "halted_during_read": halt || wasHalted, "resumed": resume && !final}
	if !halt && !wasHalted {
		info["note"] = "read with the core running (halt=false): a firmware writing its NVM can make reads inconsistent"
	}
	if resume && final {
		info["warning"] = "the core did not report running after the resume (g)"
	}
	return data, info, nil
}

// resetMode parses reset=run|halt|none. The legacy run=false means halt.
func resetMode(args map[string]any, def string) (string, error) {
	m, err := strArg(args, "reset")
	if err != nil {
		return "", err
	}
	if m == "" {
		m = def
		if run, ok := args["run"].(bool); ok {
			m = map[bool]string{true: "run", false: "halt"}[run]
		}
	}
	switch m {
	case "run", "halt", "none":
		return m, nil
	}
	return "", argErr("reset %q: want run, halt or none", m)
}

// afterScript ends a modifying call. The write left the core halted at its
// reset vector: run it, unless it is to stay halted or was halted before.
func afterScript(mode string, wasHalted bool) []string {
	if mode == "halt" || mode == "none" && wasHalted {
		return []string{keepHalted, "IsHalted"}
	}
	return []string{"r", "g", "IsHalted"}
}

// keepHalted leaves a halted core halted when the session ends. J-Link
// restarts it by default (SEGGER wiki, J-Link Command Strings).
const keepHalted = "exec SetRestartOnClose = 0"

// held is a chip that a modifying call keeps halted from its first read until
// what it wrote is verified, over all the Commander sessions in between: the
// firmware neither changes the flash under the plan nor starts from flash
// that nobody has compared yet.
type held struct {
	p         *Plugin
	id        string
	g         *geom
	chip      flashbackup.Chip
	wasHalted bool
	written   bool
}

// hold halts the chip and reads its id and the spans.
func (p *Plugin) hold(ctx context.Context, id string, g *geom, spans ...span) (*held, [][]byte, error) {
	dir, err := ownedtemp.New("hwlab-jlink-hold-")
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = dir.Close() }()
	h := &held{p: p, id: id, g: g}
	c, uid := g.chip()
	script := []string{keepHalted, "IsHalted", "h", "IsHalted"}
	saves, total := saveScript(dir, append(uid, spans...))
	out, err := p.run(flashTimeout(ctx, total), id, g.t, append(script, saves...))
	st := reHalted.FindAllStringSubmatch(out, -1)
	h.wasHalted = len(st) > 0 && st[0][1] == ""
	var data [][]byte
	switch {
	case err != nil:
	case len(st) < 2 || st[1][1] != "":
		err = status.Errorf(codes.Unknown, "J-Link: %v before the flash read; nothing was read", cortexm.ErrNotHalted)
	case cmdFailure(out) != "":
		err = status.Errorf(codes.Internal, "J-Link: flash read failed: %s", cmdFailure(out))
	default:
		if data, err = readSaved(dir, append(uid, spans...)); err != nil {
			err = status.Errorf(codes.Internal, "J-Link: %v: %v", err, tail(out, 3))
		}
	}
	if err != nil {
		if len(st) > 0 || ctx.Err() != nil { // the halt may have been done
			err = h.release(ctx, err)
		}
		return nil, nil, err
	}
	if len(uid) > 0 {
		c.UID, data = g.uid(data[0]), data[1:]
	}
	h.chip = c
	return h, data, nil
}

// release lets a core run again that ran before, unless something was written:
// then only finish does, after the comparison.
func (h *held) release(ctx context.Context, err error) error {
	switch {
	case h.written && err != nil:
		// The script may have ended before its reset.
		_, rerr := h.p.run(context.WithoutCancel(ctx), h.id, h.g.t, []string{keepHalted, "r", "IsHalted"})
		if rerr != nil {
			return errors.Join(err, fmt.Errorf("the core could not be halted at its reset vector: %w", rerr))
		}
		return fmt.Errorf("%w (the core is kept halted at its reset vector, so that what is in the flash now does not start; it runs again after a reset, a power cycle or another J-Link session)", err)
	case h.written || h.wasHalted:
		return err
	}
	_, rerr := h.p.run(context.WithoutCancel(ctx), h.id, h.g.t, []string{"g", "IsHalted"})
	if rerr != nil {
		return errors.Join(err, fmt.Errorf("the core was halted for this call and could not be resumed: %w", rerr))
	}
	return err
}

// finish lets the core run, or keeps it halted, after the flash was verified.
func (h *held) finish(ctx context.Context, res map[string]any, mode string) error {
	out, err := h.p.run(context.WithoutCancel(ctx), h.id, h.g.t, afterScript(mode, h.wasHalted))
	if err != nil {
		return fmt.Errorf("the flash was written and verified, but reset=%s failed: %w", mode, err)
	}
	res["reset"] = mode
	if mode == "none" {
		res["note_reset"] = "J-Link's flash loader resets the core before it writes: it starts anew at its reset vector"
	}
	if h, _, ok := haltState(out); ok {
		res["halted_at_end_of_session"] = h
	}
	return nil
}

func saveScript(dir *ownedtemp.Dir, spans []span) (script []string, total uint64) {
	for i, s := range spans {
		script = append(script, fmt.Sprintf("savebin %q 0x%X 0x%X", dir.File(fmt.Sprintf("saved%d.bin", i)), s.addr, s.n))
		total += s.n
	}
	return script, total
}

func readSaved(dir *ownedtemp.Dir, spans []span) (data [][]byte, err error) {
	for i, s := range spans {
		b, err := os.ReadFile(dir.File(fmt.Sprintf("saved%d.bin", i)))
		if err != nil || uint64(len(b)) != s.n {
			return nil, fmt.Errorf("savebin 0x%X+0x%X returned %d bytes: %w", s.addr, s.n, len(b), err)
		}
		data = append(data, b)
	}
	return data, nil
}

type write struct {
	addr uint64
	data []byte
}

// write programs every write with loadbin (SEGGER's flash loader erases and
// programs the touched sectors) or erases ranges, then reads back
// [rbAddr, rbAddr+rbLen) in the same halted session. loadbin and erase reset
// the core, and leave its PC in the RAM code of the flash loader when the
// session ends with the core halted. The reset at the end of the script
// brings it to the reset vector: resumed, it must not run the loader.
// A commander script cannot stop on a condition, so the id of the chip, and
// the flash the plan was made for, are saved at the start of the script and
// compared when it has ended.
func (h *held) write(ctx context.Context, before *preimage, writes []write, erases []span, rbAddr, rbLen uint64) (rb []byte, err error) {
	dir, err := ownedtemp.New("hwlab-jlink-write-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	_, spans := h.g.chip()
	ids := len(spans)
	for range before.got {
		spans = append(spans, before.span)
	}
	spans = append(spans, span{rbAddr, rbLen})
	saves, total := saveScript(dir, spans)
	script := append([]string{keepHalted, "h", "IsHalted"}, saves[:len(saves)-1]...)
	for _, e := range erases {
		script = append(script, fmt.Sprintf("erase 0x%X 0x%X", e.addr, e.addr+e.n-1))
		total += e.n
	}
	for i, w := range writes {
		f := dir.File(fmt.Sprintf("write%d.bin", i))
		if err := os.WriteFile(f, w.data, 0o600); err != nil {
			return nil, err
		}
		script = append(script, fmt.Sprintf("loadbin %q 0x%X", f, w.addr))
		total += 4 * uint64(len(w.data))
	}
	h.written = true
	out, err := h.p.run(flashTimeout(ctx, total), h.id, h.g.t, append(script, saves[len(saves)-1], "r", "IsHalted"))
	if err != nil {
		return nil, err
	}
	if halted, ok := firstHaltState(out); !ok || !halted {
		return nil, status.Errorf(codes.Unknown, "J-Link: %v: refusing to continue; the commander output: %v", cortexm.ErrNotHalted, tail(out, 3))
	}
	saved, err := readSaved(dir, spans[:len(spans)-1])
	if err != nil {
		return nil, status.Errorf(codes.DataLoss, "J-Link: the chip was not saved before the write: %v: %v", err, tail(out, 3))
	}
	before.chip = h.chip
	if ids > 0 {
		before.chip.UID = h.g.uid(saved[0])
	}
	copy(before.got, saved[ids:])
	changed := len(before.got) > 0 && !bytes.Equal(before.got[0], before.want)
	switch before.changed = changed || before.chip.UID != h.chip.UID; {
	case before.chip.UID != h.chip.UID:
		return nil, status.Errorf(codes.DataLoss, "J-Link: chip %s was written to, but chip %s was read and checked before: the board was changed in between; restore the backup of the board that is connected now", before.chip.UID, h.chip.UID)
	case changed:
		at := before.span.addr + uint64(firstDiff(before.want, before.got[0]))
		return nil, status.Errorf(codes.DataLoss, "J-Link: the flash changed between reading and writing, first at %s: the core ran in between, or the board was changed. What it wrote there is lost", hexAddr(at))
	}
	if f := cmdFailure(out); f != "" {
		return nil, status.Errorf(codes.DataLoss, "J-Link: flash write failed: %s; the flash may be partly written: restore the backup", f)
	}
	rb, err = os.ReadFile(dir.File(fmt.Sprintf("saved%d.bin", len(spans)-1)))
	if err != nil || uint64(len(rb)) != rbLen {
		return nil, status.Errorf(codes.DataLoss, "J-Link: no read-back after the write (%d of %d bytes): %v", len(rb), rbLen, tail(out, 3))
	}
	return rb, nil
}

// preimage is flash as the write session found it: read as often as got is
// long, and compared with want.
type preimage struct {
	span    span
	want    []byte
	got     [][]byte
	chip    flashbackup.Chip
	changed bool
}

// planned expects the flash that a plan was made for.
func planned(addr uint64, want []byte) *preimage {
	return &preimage{span: span{addr, uint64(len(want))}, want: want, got: make([][]byte, 1)}
}

func isBlank(b []byte) bool {
	for _, c := range b {
		if c != 0xFF {
			return false
		}
	}
	return true
}

func firstDiff(a, b []byte) int {
	for i := range a {
		if i >= len(b) || a[i] != b[i] {
			return i
		}
	}
	if len(b) > len(a) {
		return len(a)
	}
	return -1
}

// ---- info / read / verify ----

func (p *Plugin) flashInfo(ctx context.Context, args map[string]any) (map[string]any, error) {
	g, err := p.flashGeom(ctx, "", args, false)
	if err != nil {
		return nil, err
	}
	banks := make([]any, len(g.banks))
	for i, b := range g.banks {
		banks[i] = map[string]any{"base": hexAddr(b.Base), "size": float64(b.Size)}
	}
	res := map[string]any{
		"supported": true, "device": g.t.Device, "core": g.res.Entry.Core,
		"flash_base": hexAddr(g.base), "flash_bytes": float64(g.size), "flash_kb": float64(g.size >> 10), "banks": banks,
		"flash_size_source": g.sizeSource,
		"basis":             "SEGGER's device list in the installed J-Link DLL; no probe or target access",
		"read_method":       "savebin on a halted core (resumed afterwards when it was running)",
		"write_method":      "SEGGER flash loader (loadbin/erase), always read back and compared",
	}
	if len(g.res.Entry.Aliases) > 0 {
		al := make([]any, len(g.res.Entry.Aliases))
		for i, a := range g.res.Entry.Aliases {
			al[i] = a
		}
		res["aliases"] = al
	}
	if g.res.Entry.RAMSize > 0 {
		res["work_ram_base"], res["work_ram_bytes"] = hexAddr(g.res.Entry.RAMBase), float64(g.res.Entry.RAMSize)
	}
	if g.sector > 0 {
		res["sector_bytes"], res["sector_source"] = float64(g.sector), g.sectorSource
	} else {
		res["sector_bytes_note"] = "unknown: erase/program/restore need flash_sector_bytes in the device configuration"
	}
	return g.mark(res), nil
}

func (p *Plugin) flashRead(ctx context.Context, id string, args map[string]any) (map[string]any, error) {
	g, err := p.flashGeom(ctx, id, args, false)
	if err != nil {
		return nil, err
	}
	addr, err := toAddr(args["address"])
	if err != nil {
		return nil, argErr("address: %v", err)
	}
	n, err := toInt(args["length"])
	if err != nil || n < 1 || n > maxFlashFile {
		return nil, argErr("length %v: want 1..%d bytes", args["length"], maxFlashFile)
	}
	if !g.inBank(addr, uint64(n)) {
		return nil, status.Errorf(codes.OutOfRange, "read [%s, +%d) is outside the flash banks of %s (main %s+0x%X); MemoryAccess.read reads other memory", hexAddr(addr), n, g.t.Device, hexAddr(g.base), g.size)
	}
	path, err := strArg(args, "path")
	if err != nil {
		return nil, err
	}
	if path == "" && n > maxFlashInline {
		return nil, argErr("length %d: at most %d bytes inline; pass path=<new file> for more", n, maxFlashInline)
	}
	overwrite, err := boolArg(args, "overwrite", false)
	if err != nil {
		return nil, err
	}
	halt, err := boolArg(args, "halt", true)
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	data, info, err := p.readSpans(ctx, id, g.t, []span{{addr, uint64(n)}}, halt)
	if err != nil {
		return nil, err
	}
	el := time.Since(t0)
	res := map[string]any{"address": hexAddr(addr), "length": float64(n), "sha256": sha(data[0]), "elapsed_ms": float64(el.Milliseconds()),
		"probe_serial": NormalizeSerial(id), "via": "J-Link Commander savebin"}
	for k, v := range info {
		res[k] = v
	}
	if path == "" {
		res["hex"] = hex.EncodeToString(data[0])
		return g.mark(res), nil
	}
	if err := ownedtemp.WriteFile(path, data[0], overwrite); err != nil {
		return nil, argErr("path %s: %v", path, err)
	}
	res["path"] = path
	return g.mark(res), nil
}

func (p *Plugin) flashVerify(ctx context.Context, id string, args map[string]any) (map[string]any, error) {
	g, err := p.flashGeom(ctx, id, args, false)
	if err != nil {
		return nil, err
	}
	path, err := strArg(args, "path")
	if err != nil {
		return nil, err
	}
	img, err := readImage(path, args, &g.base)
	if err != nil {
		return nil, err
	}
	spans := make([]span, len(img))
	for i, w := range img {
		if !g.inBank(w.addr, uint64(len(w.data))) {
			return nil, status.Errorf(codes.OutOfRange, "image %s: [%s, +%d) is outside the flash of %s", path, hexAddr(w.addr), len(w.data), g.t.Device)
		}
		spans[i] = span{w.addr, uint64(len(w.data))}
	}
	got, info, err := p.readSpans(ctx, id, g.t, spans, true)
	if err != nil {
		return nil, err
	}
	var n int
	for i, w := range img {
		if d := firstDiff(w.data, got[i]); d >= 0 {
			return nil, status.Errorf(codes.DataLoss, "verify FAILED: flash differs from %s first at %s (file 0x%02x, flash 0x%02x)", path, hexAddr(w.addr+uint64(d)), w.data[d], got[i][d])
		}
		n += len(w.data)
	}
	res := map[string]any{"verified": true, "path": path, "length": float64(n), "probe_serial": NormalizeSerial(id)}
	if len(img) == 1 {
		res["address"], res["sha256"] = hexAddr(img[0].addr), sha(img[0].data)
	}
	for k, v := range info {
		res[k] = v
	}
	return g.mark(res), nil
}

// ---- images ----

// readImage loads a raw .bin (at address/base, default def) or an Intel HEX
// file as address-sorted, non-overlapping runs. The content decides which.
func readImage(path string, args map[string]any, def *uint64) ([]write, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bin", ".hex", ".ihex", ".ihx":
	case "":
		if path == "" {
			return nil, argErr("path: the image file is required")
		}
		fallthrough
	default:
		return nil, argErr("path %s: want a .bin (with address) or an Intel .hex file; convert other formats with objcopy", path)
	}
	segs, _, err := progarg.LoadSegments(path, args, def, maxFlashFile)
	if err != nil {
		return nil, argErr("%v", err)
	}
	out := make([]write, len(segs))
	for i, s := range segs {
		out[i] = write{s.Addr, s.Data}
	}
	return out, nil
}

// ---- backup ----

func (p *Plugin) flashBackup(ctx context.Context, id string, args map[string]any) (map[string]any, error) {
	g, err := p.flashGeom(ctx, id, args, false)
	if err != nil {
		return nil, err
	}
	dir, err := strArg(args, "dir")
	if err != nil {
		return nil, err
	}
	if dir == "" {
		dir = defaultBackupDir()
	}
	t0 := time.Now()
	data, live, info, err := p.readChip(ctx, id, g, span{g.base, g.size}, span{g.base, g.size})
	if err != nil {
		return nil, err
	}
	m := manifest{Format: backupFormat, SizeBytes: int(g.size), SHA256: sha(data[0]), SecondRead: sha(data[1]),
		Device: g.t.Device, FlashBase: hexAddr(g.base), ReadSeconds: time.Since(t0).Seconds(), Halted: true, ProbeSerial: NormalizeSerial(id)}
	if m.SHA256 != m.SecondRead {
		i := firstDiff(data[0], data[1])
		return nil, status.Errorf(codes.DataLoss, "the two full-flash reads differ (%s vs %s, first at %s): no backup was stored", m.SHA256, m.SecondRead, hexAddr(g.base+uint64(i)))
	}
	path, reused, err := g.publish(dir, data[0], live, &m)
	if err != nil {
		return nil, err
	}
	res := map[string]any{
		"path": path, "manifest": path + ".json", "already_present": reused, "chip_uid": m.Chip.UID, "chip_uid_source": live.Source, "size_bytes": float64(g.size), "flash_base": m.FlashBase,
		"sha256": m.SHA256, "second_read_sha256": m.SecondRead, "identical_reads": true, "read_seconds": m.ReadSeconds,
		"probe_serial": m.ProbeSerial,
		"note":         "main flash bank only; local artifact: it holds the complete firmware, never commit it",
	}
	for k, v := range info {
		res[k] = v
	}
	return g.mark(res), nil
}

var reUnsafe = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)

func safeName(s string) string { return reUnsafe.ReplaceAllString(s, "_") }

// uidRegs are the unique-id registers of parts SEGGER names. Sources: Silicon
// Labs GSDK headers (EFR32xG1x DEVINFO.UNIQUEL/H; xG21 to xG28 but xG26 DEVINFO.EUI64L/H),
// Nordic nrfx headers (nRF51/nRF52 FICR.DEVICEID, nRF5340 application core
// FICR.INFO.DEVICEID), ST reference manuals (UID96; STM32WB: UID64).
var uidRegs = []struct {
	device  *regexp.Regexp
	addr    uint64
	n       uint64
	name    string
	msbLast bool // printed with the last byte first, like an EUI64
}{
	{regexp.MustCompile(`(?i)^EFR32[A-Z]{2}1[^0-9]|^EFR32[A-Z]{2}1[2-4]`), 0x0FE081F0, 8, "DEVINFO.UNIQUE", true},
	{regexp.MustCompile(`(?i)^(EFR32[A-Z]{2}|[BFMZ]GM)2[1-578]`), 0x0FE08048, 8, "DEVINFO.EUI64", true},
	{regexp.MustCompile(`(?i)^NRF5[12]`), 0x10000060, 8, "FICR.DEVICEID", false},
	{regexp.MustCompile(`(?i)^NRF5340.*APP`), 0x00FF0204, 8, "FICR.INFO.DEVICEID", false},
	{regexp.MustCompile(`(?i)^STM32F1`), 0x1FFFF7E8, 12, "UID96", false},
	{regexp.MustCompile(`(?i)^STM32F4`), 0x1FFF7A10, 12, "UID96", false},
	{regexp.MustCompile(`(?i)^STM32WB5`), 0x1FFF7580, 8, "UID64", false},
}

// chip is what is known of the target before its id is read, and where that is.
func (g *geom) chip() (flashbackup.Chip, []span) {
	c := flashbackup.Chip{Kind: strings.ToUpper(g.t.Device), Geometry: fmt.Sprintf("%s, %d bytes", hexAddr(g.base), g.size), Source: "no unique-id register is known for " + g.t.Device}
	for _, r := range uidRegs {
		if r.device.MatchString(g.t.Device) {
			c.Source = fmt.Sprintf("%s (%s)", r.name, hexAddr(r.addr))
			return c, []span{{r.addr, r.n}}
		}
	}
	return c, nil
}

// uid prints the id register the way Silicon Labs' tools and labels do.
func (g *geom) uid(b []byte) string {
	b = bytes.Clone(b)
	for _, r := range uidRegs {
		if r.msbLast && r.device.MatchString(g.t.Device) {
			slices.Reverse(b)
			break
		}
	}
	return hex.EncodeToString(b)
}

// readChip reads spans and the unique id of the chip in one halted Commander
// session: the bytes and the id are of the same chip.
func (p *Plugin) readChip(ctx context.Context, id string, g *geom, spans ...span) ([][]byte, flashbackup.Chip, map[string]any, error) {
	c, uid := g.chip()
	data, info, err := p.readSpans(ctx, id, g.t, append(uid, spans...), true)
	if err != nil {
		return nil, c, nil, err
	}
	if len(uid) > 0 {
		c.UID, data = g.uid(data[0]), data[1:]
	}
	return data, c, info, nil
}

// publish stores a backup of the main bank.
func (g *geom) publish(dir string, data []byte, c flashbackup.Chip, m *manifest) (string, bool, error) {
	return flashbackup.Set{Prefix: "jlink-flash-" + safeName(g.t.Device), Chip: c,
		Regions: []flashbackup.Region{{Name: "main flash", Data: data, SecondRead: m.SecondRead}}}.Publish(dir, m)
}

// oldChip is the chip by the manifest's own fields.
func (m *manifest) oldChip(size int, source string) flashbackup.Chip {
	c := flashbackup.Chip{Kind: strings.ToUpper(m.Device), Geometry: fmt.Sprintf("%s, %d bytes", m.FlashBase, size), Source: source}
	if m.FlashJEDEC != "" {
		c.Geometry += ", jedec " + m.FlashJEDEC
	}
	return c
}

// loadBackup reads a backup file and checks it against its manifest.
func loadBackup(path string) ([]byte, *manifest, error) {
	m := &manifest{}
	data, _, err := flashbackup.Load(path, m)
	if err != nil {
		return nil, nil, err
	}
	if m.Format != backupFormat {
		return nil, nil, fmt.Errorf("manifest format %q is not %s", m.Format, backupFormat)
	}
	if m.Chip == nil {
		c := m.oldChip(len(data[""]), "an earlier version did not record it")
		m.Chip = &c
	}
	return data[""], m, nil
}

// backupFor loads the backup named by args[key] and checks it is of this type
// of chip.
func backupFor(args map[string]any, key string, g *geom) (string, []byte, *manifest, error) {
	path, b, m, err := flashbackup.Named(args, key, loadBackup)
	if err != nil {
		return path, nil, nil, err
	}
	c, _ := g.chip()
	return path, b, m, m.Fits(path, c)
}

// gate requires that every affected sector still holds what the backup holds
// (or is erased, which is what an earlier erase covered by the backup leaves).
func gate(path string, b []byte, m *manifest, g *geom, lo uint64, cur []byte) (map[string]any, error) {
	for off := uint64(0); off < uint64(len(cur)); off += g.sector {
		end := min(off+g.sector, uint64(len(cur)))
		sec := cur[off:end]
		bo := lo + off - g.base
		if !bytes.Equal(sec, b[bo:bo+(end-off)]) && !isBlank(sec) {
			return nil, status.Errorf(codes.FailedPrecondition, "the backup %s no longer matches the sector at %s: the flash changed after the backup, take a new backup", path, hexAddr(lo+off))
		}
	}
	return map[string]any{"path": path, "sha256": m.SHA256, "affected_sectors_match_flash": true}, nil
}

// ---- program / erase / restore ----

// sectorRuns returns the runs of consecutive sectors in which want differs
// from cur, as writes of want.
func sectorRuns(lo, sector uint64, cur, want []byte) []write {
	var out []write
	for off := uint64(0); off < uint64(len(cur)); off += sector {
		end := off + sector
		if bytes.Equal(cur[off:end], want[off:end]) {
			continue
		}
		if n := len(out); n > 0 && out[n-1].addr+uint64(len(out[n-1].data)) == lo+off {
			out[n-1].data = want[out[n-1].addr-lo : end]
			continue
		}
		out = append(out, write{lo + off, want[off:end]})
	}
	return out
}

func needsErase(cur, want []byte) bool {
	for i := range cur {
		if want[i]&^cur[i] != 0 {
			return true
		}
	}
	return false
}

func (p *Plugin) program(ctx context.Context, id string, args map[string]any) (_ map[string]any, err error) {
	if fl, _ := args["flash_loader"].(string); fl != "" {
		if fl != FlashLoaderPHY62xx {
			return nil, argErr("unknown flash_loader %q (supported: %s)", fl, FlashLoaderPHY62xx)
		}
		if err := p.needFlash(id, args, false); err != nil {
			return nil, err
		}
		if err := tokenIs(args, "confirm", tokProgram, "programming flash"); err != nil {
			return nil, err
		}
		path, err := strArg(args, "path")
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(filepath.Ext(path), ".bin") {
			return nil, argErr("flash_loader %s takes a .bin file", fl)
		}
		if _, err := progarg.ReadRawFile(path, maxFlashFile, args["raw"] == true); err != nil {
			return nil, argErr("%v", err)
		}
		t, err := p.needTarget(ctx, args)
		if err != nil {
			return nil, err
		}
		return p.programPHY62xx(ctx, id, t, path, args)
	}
	if err := p.needFlash(id, args, false); err != nil {
		return nil, err
	}
	if err := tokenIs(args, "confirm", tokProgram, "programming flash"); err != nil {
		return nil, err
	}
	path, err := strArg(args, "path")
	if err != nil {
		return nil, err
	}
	img, err := readImage(path, args, nil)
	if err != nil {
		return nil, err
	}
	mode, err := resetMode(args, "run")
	if err != nil {
		return nil, err
	}
	g, err := p.flashGeom(ctx, id, args, true)
	if err != nil {
		return nil, err
	}
	if err := g.needSectors(); err != nil {
		return nil, err
	}
	first, last := img[0], img[len(img)-1]
	end := last.addr + uint64(len(last.data))
	if !g.inMain(first.addr, end-first.addr) {
		return nil, status.Errorf(codes.OutOfRange, "image %s [%s, %s) is outside the main flash %s+0x%X of %s", path, hexAddr(first.addr), hexAddr(end), hexAddr(g.base), g.size, g.t.Device)
	}
	bpath, b, m, err := backupFor(args, "backup", g)
	if err != nil {
		return nil, err
	}
	lo, n := g.cover(first.addr, end-first.addr)
	h, cur, err := p.hold(ctx, id, g, span{lo, n})
	if err != nil {
		return nil, err
	}
	defer func() { err = h.release(ctx, err) }()
	want := append([]byte(nil), cur[0]...)
	var imgBytes []byte
	for _, w := range img {
		copy(want[w.addr-lo:], w.data)
		imgBytes = append(imgBytes, w.data...)
	}
	if needsErase(cur[0], want) {
		if err := p.needPerm(id, args, "allow_erase", "this image needs sectors erased (a bit must go from 0 to 1): that"); err != nil {
			return nil, err
		}
	}
	if err := m.ForChange(bpath, h.chip, nil); err != nil {
		return nil, err
	}
	bk, err := gate(bpath, b, m, g, lo, cur[0])
	if err != nil {
		return nil, err
	}
	runs := sectorRuns(lo, g.sector, cur[0], want)
	res := map[string]any{"programmed": path, "address": hexAddr(first.addr), "length": float64(len(imgBytes)), "sha256": sha(imgBytes),
		"sectors_covered": float64(n / g.sector), "backup": bk, "probe_serial": NormalizeSerial(id),
		"basis": "the covering sectors are read, the image is merged over them (bytes outside the image are preserved), only changed sectors are written with SEGGER's flash loader (loadbin), and the covering sectors are read back and compared"}
	if len(runs) == 0 {
		res["unchanged"], res["verified"] = true, true
		return g.mark(res), nil
	}
	t0 := time.Now()
	rb, err := h.write(ctx, planned(lo, cur[0]), runs, nil, lo, n)
	if err != nil {
		return nil, err
	}
	if d := firstDiff(want, rb); d >= 0 {
		return nil, status.Errorf(codes.DataLoss, "verify FAILED at %s after programming (want 0x%02x, flash 0x%02x): restore the backup %s", hexAddr(lo+uint64(d)), want[d], rb[d], bpath)
	}
	var changed uint64
	for _, r := range runs {
		changed += uint64(len(r.data))
	}
	res["verified"], res["sectors_written"], res["elapsed_ms"] = true, float64(changed/g.sector), float64(time.Since(t0).Milliseconds())
	res["was_halted"] = h.wasHalted
	return g.mark(res), h.finish(ctx, res, mode)
}

func (p *Plugin) flashErase(ctx context.Context, id string, args map[string]any) (_ map[string]any, err error) {
	mode, err := strArg(args, "mode")
	if err != nil {
		return nil, err
	}
	if mode != "region" && mode != "chip" {
		return nil, argErr("mode %q: want region or chip (there is no implicit mode)", mode)
	}
	if mode == "chip" {
		if err := progarg.Unused(args, "mode=chip", progarg.WholeFlash...); err != nil {
			return nil, argErr("%v", err)
		}
	}
	if err := p.needFlash(id, args, true); err != nil {
		return nil, err
	}
	if mode == "chip" {
		if err := p.needPerm(id, args, "allow_chip_erase", "erasing the whole flash"); err != nil {
			return nil, err
		}
		if err := tokenIs(args, "confirm", tokEraseChip, "whole-flash erase"); err != nil {
			return nil, err
		}
	} else if args["confirm"] != tokEraseChip { // a region may turn out to be the whole flash
		if err := tokenIs(args, "confirm", tokEraseReg, "erasing a flash region"); err != nil {
			return nil, err
		}
	}
	rmode, err := resetMode(args, "none")
	if err != nil {
		return nil, err
	}
	g, err := p.flashGeom(ctx, id, args, true)
	if err != nil {
		return nil, err
	}
	if err := g.needSectors(); err != nil {
		return nil, err
	}
	lo, n := g.base, g.size
	if mode == "region" {
		addr, err := toAddr(args["address"])
		if err != nil {
			return nil, argErr("address: %v", err)
		}
		l, err := toInt(args["length"])
		if err != nil || l < 1 {
			return nil, argErr("length %v: want at least 1 byte", args["length"])
		}
		if !g.inMain(addr, uint64(l)) {
			return nil, status.Errorf(codes.OutOfRange, "erase [%s, +%d) is outside the main flash %s+0x%X", hexAddr(addr), l, hexAddr(g.base), g.size)
		}
		if cl, cn := g.cover(addr, uint64(l)); cl != addr || cn != uint64(l) {
			return nil, argErr("[%s, +%d) does not start and end on %d-byte sector boundaries (the covering sectors are %s..%s)", hexAddr(addr), l, g.sector, hexAddr(cl), hexAddr(cl+cn))
		}
		lo, n = addr, uint64(l)
		if whole := n == g.size; whole {
			if err := p.needPerm(id, args, "allow_chip_erase", "this region is the whole flash: erasing it"); err != nil {
				return nil, err
			}
			if err := tokenIs(args, "confirm", tokEraseChip, "this region is the whole flash: erasing it"); err != nil {
				return nil, err
			}
		} else if err := tokenIs(args, "confirm", tokEraseReg, "erasing a flash region"); err != nil {
			return nil, err
		}
	}
	bpath, b, m, err := backupFor(args, "backup", g)
	if err != nil {
		return nil, err
	}
	h, cur, err := p.hold(ctx, id, g, span{lo, n})
	if err != nil {
		return nil, err
	}
	defer func() { err = h.release(ctx, err) }()
	if err := m.ForChange(bpath, h.chip, nil); err != nil {
		return nil, err
	}
	bk, err := gate(bpath, b, m, g, lo, cur[0])
	if err != nil {
		return nil, err
	}
	t0 := time.Now()
	rb, err := h.write(ctx, planned(lo, cur[0]), nil, []span{{lo, n}}, lo, n)
	if err != nil {
		return nil, err
	}
	if !isBlank(rb) {
		i := bytes.IndexFunc(rb, func(r rune) bool { return r != 0xFF })
		return nil, status.Errorf(codes.DataLoss, "erase FAILED: flash is not blank (first at about %s); restore the backup %s", hexAddr(lo+uint64(max(i, 0))), bpath)
	}
	res := map[string]any{"mode": mode, "address": hexAddr(lo), "length": float64(n), "sectors_erased": float64(n / g.sector), "verified_erased": true,
		"backup": bk, "was_halted": h.wasHalted, "elapsed_ms": float64(time.Since(t0).Milliseconds()), "probe_serial": NormalizeSerial(id),
		"note": "mode=chip erases the main flash bank only (other banks such as user data pages are left alone); every byte was read back as 0xFF"}
	return g.mark(res), h.finish(ctx, res, rmode)
}

func (p *Plugin) flashRestore(ctx context.Context, id string, args map[string]any) (_ map[string]any, err error) {
	if err := p.needFlash(id, args, true); err != nil {
		return nil, err
	}
	if err := tokenIs(args, "confirm", tokRestore, "restoring flash"); err != nil {
		return nil, err
	}
	mode, err := resetMode(args, "run")
	if err != nil {
		return nil, err
	}
	g, err := p.flashGeom(ctx, id, args, true)
	if err != nil {
		return nil, err
	}
	if err := g.needSectors(); err != nil {
		return nil, err
	}
	bpath, err := progarg.BackupPath(args)
	if err != nil {
		return nil, argErr("%v", err)
	}
	args["path"] = bpath
	path, b, m, err := backupFor(args, "path", g)
	if err != nil {
		if status.Code(err) == codes.PermissionDenied {
			return nil, argErr("path: the backup .bin is required")
		}
		return nil, err
	}
	t0 := time.Now()
	h, cur, err := p.hold(ctx, id, g, span{g.base, g.size}, span{g.base, g.size})
	if err != nil {
		return nil, err
	}
	defer func() { err = h.release(ctx, err) }()
	clone, err := m.ForRestore(path, h.chip, args, true)
	if err != nil {
		return nil, err
	}
	// save keeps what one read of this chip returned as a backup of it.
	save := func(first []byte, second string, chip flashbackup.Chip) (string, error) {
		om := manifest{Format: backupFormat, SizeBytes: len(first), SHA256: sha(first), SecondRead: second, Device: g.t.Device, FlashBase: hexAddr(g.base),
			ReadSeconds: time.Since(t0).Seconds(), Halted: true, ProbeSerial: NormalizeSerial(id)}
		own, _, err := g.publish(defaultBackupDir(), first, chip, &om)
		return own, err
	}
	own, err := flashbackup.Receive(clone, func() (map[string]any, error) {
		path, err := save(cur[0], sha(cur[1]), h.chip)
		return map[string]any{"path": path}, err
	})
	if err != nil {
		return nil, err
	}
	defer func() { err = own.Wrap(err) }()
	runs := sectorRuns(g.base, g.sector, cur[0], b)
	res := map[string]any{"restored": true, "path": path, "sha256": m.SHA256, "probe_serial": NormalizeSerial(id)}
	own.Report(res)
	if len(runs) == 0 {
		res["unchanged"], res["whole_flash_matches_backup"] = true, true
		return g.mark(res), nil
	}
	before := &preimage{} // this chip's own state is meant to be replaced
	if clone {
		before = planned(g.base, cur[0])
		before.got = make([][]byte, 2) // twice, like any backup
	}
	rb, err := h.write(ctx, before, runs, nil, g.base, g.size)
	if clone && before.changed {
		// The commander cannot stop on a wrong chip: keep what was there.
		kept, serr := save(before.got[0], sha(before.got[1]), before.chip)
		return nil, errors.Join(status.Errorf(codes.DataLoss, "the chip or its flash changed between reading and writing, and was overwritten with %s. What it held right before the write is in %s", path, kept), serr, err)
	}
	if err != nil {
		return nil, err
	}
	if sha(rb) != m.SHA256 {
		return nil, status.Errorf(codes.DataLoss, "restore FAILED: whole-flash SHA-256 %s differs from the backup %s", sha(rb), m.SHA256)
	}
	var changed uint64
	for _, r := range runs {
		changed += uint64(len(r.data))
	}
	res["whole_flash_matches_backup"], res["sectors_written"] = true, float64(changed/g.sector)
	res["elapsed_ms"], res["was_halted"] = float64(time.Since(t0).Milliseconds()), h.wasHalted
	return g.mark(res), h.finish(ctx, res, mode)
}
