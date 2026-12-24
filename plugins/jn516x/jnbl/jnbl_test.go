package jnbl

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"github.com/faronov/hwlab/internal/testutil"
	"os"
	"testing"
	"time"
)

func TestFrameChecksum(t *testing.T) {
	// GET_CHIPID: length 2, type 0x32, XOR checksum 0x30.
	if f := Frame(MsgChipID, nil); !bytes.Equal(f, []byte{0x02, 0x32, 0x30}) {
		t.Fatalf("% x", f)
	}
	f := Frame(MsgFlashRead, []byte{0x00, 0x01, 0x00, 0x00, 0x80, 0x00})
	var x byte
	for _, b := range f {
		x ^= b
	}
	if f[0] != 8 || x != 0 {
		t.Fatalf("% x", f)
	}
}

// lossy drops the n-th answer of the wrapped link.
type lossy struct {
	*Sim
	drop, writes int
}

func (l *lossy) Write(p []byte) (int, error) {
	l.writes++
	n, err := l.Sim.Write(p)
	if l.writes == l.drop {
		_ = l.ResetInput()
	}
	return n, err
}

func TestIdempotentRequestsAreRetried(t *testing.T) {
	s := NewSim()
	l := &lossy{Sim: s, drop: 2}
	c := New(l)
	c.Timeout = 50 * time.Millisecond
	if err := c.SelectFlash(FlashInternal); err != nil {
		t.Fatal(err)
	}
	b, err := c.Read(SpaceFlash, 0, 300, nil)
	if err != nil || !bytes.Equal(b, s.Flash[:300]) || c.Stats().Retries != 1 {
		t.Fatalf("%v retries=%d", err, c.Stats().Retries)
	}
	l.drop = l.writes + 1
	if err := c.SetBaud(38400); !errors.Is(err, ErrTimeout) || s.Commands[MsgSetBaud] != 1 {
		t.Fatalf("a state-changing request must not be repeated: %v", err)
	}
}

// late delays the answer to the n-th request beyond the client's timeout.
type late struct {
	*Sim
	at, writes int
	delay      time.Duration
}

func (l *late) Write(p []byte) (int, error) {
	l.writes++
	n, err := l.Sim.Write(p)
	if l.writes == l.at {
		l.mu.Lock()
		held := l.out
		l.out = nil
		l.mu.Unlock()
		go func() {
			time.Sleep(l.delay)
			l.mu.Lock()
			l.out = append(l.out, held...)
			l.mu.Unlock()
		}()
	}
	return n, err
}

func TestLateAnswerDoesNotShiftLaterAnswers(t *testing.T) {
	s := NewSim()
	c := New(&late{Sim: s, at: 2, delay: 60 * time.Millisecond})
	c.Timeout = 40 * time.Millisecond
	if err := c.SelectFlash(FlashInternal); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []uint32{0x100, 0x200, 0x300} {
		b, err := c.ReadChunk(SpaceFlash, addr, 16)
		if err != nil || !bytes.Equal(b, s.Flash[addr:addr+16]) {
			t.Fatalf("0x%x: % x %v", addr, b, err)
		}
		// Let a late answer to an earlier request arrive now.
		time.Sleep(50 * time.Millisecond)
	}
	if c.Stats().Retries != 1 {
		t.Fatalf("retries %d", c.Stats().Retries)
	}
}

func TestIdentifyJN5169(t *testing.T) {
	s := NewSim()
	s.ReportBL = false
	c := New(s)
	ch, err := Identify(c, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Name != "JN5169" || ch.FlashBytes != 512<<10 || ch.RAMBytes != 32<<10 || ch.FirmwareID != 0x0F03000B || ch.Bootloader != 0x000B0002 ||
		!ch.Writable || ch.MAC() != SimFactoryMAC || ch.CustomerMACSet() || ch.Settings.CRP != CRPNone || ch.EEPROMBytes != 16<<10-64 {
		t.Fatalf("%+v", ch)
	}
}

func TestIdentifyJN5164FromATESettings(t *testing.T) {
	s := NewSim()
	s.ChipIDVal = 0x10408686
	// Three copies of the ATE word: flash code 4 (160 KiB), RAM code 3.
	for i := 0; i < 3; i++ {
		binary.BigEndian.PutUint32(s.Index[0x500+4*i:], 0xFFFFFFF4)
	}
	ch, err := Identify(New(s), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Name != "JN5164" || ch.FlashBytes != 160<<10 || ch.FirmwareID != 0x04030008 || ch.EEPROMBytes != 4<<10-64 {
		t.Fatalf("%+v", ch)
	}
}

func TestUnsupportedPartsAreReadOnly(t *testing.T) {
	for id, want := range map[uint32]string{0x1000A686: "JN517x", 0x12345678: "unknown"} {
		s := NewSim()
		s.ChipIDVal = id
		ch, err := Identify(New(s), time.Second)
		if err != nil || ch.Writable || ch.FlashBytes != 0 || !bytes.Contains([]byte(ch.Name), []byte(want)) {
			t.Fatalf("%x: %+v %v", id, ch, err)
		}
	}
}

func TestDecodeSettings(t *testing.T) {
	if s := DecodeSettings(0xFFFFFFFF); s.CRP != CRPNone || !s.CPUJTAG || s.ExtFlashEnc {
		t.Fatalf("%+v", s)
	}
	// CRP bits 01 (read protection), JTAG off.
	if s := DecodeSettings(0xFFFFFF9E); s.CRP != CRPReadProtected || s.CPUJTAG {
		t.Fatalf("%+v", s)
	}
	if s := DecodeSettings(0xFFFFFF8F); s.CRP != CRPNoUART {
		t.Fatalf("%+v", s)
	}
}

func TestParseImage(t *testing.T) {
	bin := SimImage(64)
	im, err := ParseImage(bin, false)
	if err != nil || !im.Prefixed || im.FirmwareID != 0x0F03000B || len(im.Data) != 64 {
		t.Fatalf("%+v %v", im, err)
	}
	im, err = ParseImage(bin[4:], false)
	if err != nil || im.Prefixed || !im.Raw {
		t.Fatalf("raw dump: %+v %v", im, err)
	}
	if _, err := ParseImage([]byte{1, 2, 3, 4, 5}, false); err == nil {
		t.Fatal("garbage accepted")
	}
	if im, err := ParseImage([]byte{1, 2, 3}, true); err != nil || len(im.Data) != 3 {
		t.Fatal("format=raw")
	}
}

func TestParseExtension(t *testing.T) {
	ext, err := ParseExtension(SimExtension(), 32<<10)
	if err != nil || ext.TextStart != 0x04000400 || ext.TextLen != 0x200 || ext.BSSStart != 0x04000800 || ext.BSSLen != 0x40 || ext.Reset != 0x04000401 {
		t.Fatalf("%+v %v", ext, err)
	}
	if _, err := ParseExtension(SimExtension(), 1<<10); err == nil {
		t.Fatal("an extension outside RAM must be refused")
	}
	if _, err := ParseExtension(SimImage(0x40)[4:], 32<<10); err == nil {
		t.Fatal("an unprefixed file is not an extension")
	}
}

// NXP's JN5169 extension as OpenLumi ships it (2,871 bytes, sha256
// 3a703b62..., the same in lumi-22.03 to lumi-25.12) declares 2,812 bytes of
// text but carries 2,811: the last word is partial. It is proprietary and
// not in the repository; JN516X_EXTENSION names a copy (else the test skips).
func TestParseExtensionOfOpenLumisFile(t *testing.T) {
	path := os.Getenv("JN516X_EXTENSION")
	if path == "" {
		t.Skip("JN516X_EXTENSION not set")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skip(err)
	}
	ext, err := ParseExtension(b, 32<<10)
	if err != nil {
		t.Fatal(err)
	}
	if ext.TextStart != 0x04000400 || ext.TextLen != 2812 || len(ext.Text) != 2812 || ext.Padded != 1 || ext.Reset != 0x04000BE9 {
		t.Fatalf("%+v", ext.Header)
	}
}

func TestParseExtensionTakesOnlyAPartialLastWord(t *testing.T) {
	full := SimExtension()
	for cut, ok := range map[int]bool{0: true, 1: true, 3: true, 4: false, 9: false} {
		ext, err := ParseExtension(full[:len(full)-cut], 32<<10)
		if (err == nil) != ok {
			t.Fatalf("cut %d: %v", cut, err)
		}
		if ok && (len(ext.Text) != 0x200 || ext.Padded != cut || !bytes.Equal(ext.Text[:0x200-cut], full[4+0x38:len(full)-cut])) {
			t.Fatalf("cut %d: %+v", cut, ext.Header)
		}
	}
}

// A read-protected JN5169 as seen on hardware: the index sector reads,
// its customer settings say CRP level 1, flash reads are refused.
func TestIdentifyReadProtectedBySettings(t *testing.T) {
	s := NewSim()
	for i := 0; i < 3; i++ {
		binary.BigEndian.PutUint32(s.Index[0x510+4*i:], 0xFFFFFF9E)
	}
	ch, err := Identify(New(s), time.Second)
	if err != nil || ch.Settings.CRP != CRPReadProtected || ch.Writable || !ch.MACReadable {
		t.Fatalf("%+v %v", ch, err)
	}
}

// An unanswered read is a link failure, never taken for read protection.
func TestIdentifyLinkFailureIsNotReadProtection(t *testing.T) {
	s := NewSim()
	s.IndexSilent = true
	c := New(s)
	c.Retries = 0
	DrainQuiet = 5 * time.Millisecond
	ch, err := Identify(c, 50*time.Millisecond)
	if err == nil {
		t.Fatalf("identified %+v", ch)
	}
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("got %v", err)
	}
	// An explicit refusal still means protection.
	s = NewSim()
	s.IndexProtected = true
	ch, err = Identify(New(s), time.Second)
	if err != nil || ch.Settings.CRP != CRPReadProtected {
		t.Fatalf("%+v %v", ch, err)
	}
}

func TestWiringLevels(t *testing.T) {
	w := Wiring{Entry: EntryDTRRTS, Circuit: CircuitDirect}
	if d, r, ok := w.Levels(true, true); !d || !r || !ok {
		t.Fatal("direct: both asserted")
	}
	w.Entry = EntryRTSDTR
	if d, r, _ := w.Levels(true, false); d || !r {
		t.Fatal("rts-dtr: RTS drives MISO")
	}
	w.Circuit = CircuitInverted
	if d, r := w.Idle(); !d || !r {
		t.Fatal("inverted idles asserted")
	}
	w.Circuit = CircuitCrossed
	if _, _, ok := w.Levels(true, true); ok {
		t.Fatal("crossed cannot hold both low")
	}
}

func TestEnterAllCircuits(t *testing.T) {
	h, sm, st := EntryHold, EntrySample, EntryStep
	EntryHold, EntrySample, EntryStep = time.Millisecond, time.Millisecond, time.Millisecond
	t.Cleanup(func() { EntryHold, EntrySample, EntryStep = h, sm, st })
	for _, e := range []Entry{EntryDTRRTS, EntryRTSDTR} {
		for _, c := range Circuits {
			w := Wiring{Entry: e, Circuit: c}
			s := NewSim()
			s.Wiring = w
			s.ManualReset(false)
			if s.InBootloader() {
				t.Fatal("sim must start in the application")
			}
			if _, err := w.Enter(t.Context(), func(d, r bool) (bool, error) { return true, s.SetLines(d, r) }); err != nil {
				t.Fatal(err)
			}
			if !s.InBootloader() {
				t.Fatalf("%v: not in the bootloader: %v", w, s.Boots)
			}
			if err := w.ResetToApp(t.Context(), func(d, r bool) (bool, error) { return true, s.SetLines(d, r) }); err != nil || s.LastBoot() != "app" {
				t.Fatalf("%v: reset to app: %v %v", w, err, s.Boots)
			}
		}
	}
}

// Only the authentication status counts as read protection.
func TestIdentifyOtherRefusalsAreNotReadProtection(t *testing.T) {
	for _, st := range []byte{StatusInvalid, StatusNotSupported, StatusFailed, StatusReadFail} {
		s := NewSim()
		s.IndexStatus = st
		ch, err := Identify(New(s), time.Second)
		if err == nil {
			t.Fatalf("status 0x%02X: identified %+v", st, ch)
		}
	}
}

// A real application (JN516X_IMAGE names an NXP .bin, e.g. a zigate-jn5169
// hub image) is complete by its header; its first 4 KiB are not.
func TestCheckApplicationOnARealImage(t *testing.T) {
	path := os.Getenv("JN516X_IMAGE")
	if path == "" {
		t.Skip("JN516X_IMAGE not set")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	im, err := ParseImage(b, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckApplication(im.Data); err != nil {
		t.Fatalf("whole image: %v", err)
	}
	if err := CheckApplication(im.Data[:0x1000-4]); err == nil {
		t.Fatal("the first 4 KiB pass")
	}
}

func FuzzImage(f *testing.F) {
	f.Add(SimImage(0x100))
	f.Add(SimImage(0x100)[4:])
	f.Add(SimExtension())
	f.Fuzz(func(t *testing.T, b []byte) {
		im, err := ParseImage(b, false)
		if err != nil {
			return
		}
		if im.CheckImage() == nil && binary.BigEndian.Uint32(im.Data[0x20:]) > uint32(len(im.Data)) {
			t.Fatal("a truncated application passes")
		}
		if x, err := ParseExtension(b, 32<<10); err == nil && len(x.Text) != int(x.TextLen) {
			t.Fatalf("%+v", x)
		}
	})
}

// A sequence that stops early, by a cancelled call or a failed line change,
// ends with both lines released.
func TestInterruptedSequencesReleaseThePins(t *testing.T) {
	h, sm, st := EntryHold, EntrySample, EntryStep
	EntryHold, EntrySample, EntryStep = time.Millisecond, time.Millisecond, time.Millisecond
	t.Cleanup(func() { EntryHold, EntrySample, EntryStep = h, sm, st })
	for _, c := range Circuits {
		w := Wiring{Entry: EntryDTRRTS, Circuit: c}
		d, r := w.Idle()
		var last [2]bool
		set := func(d, r bool) (bool, error) { last = [2]bool{d, r}; return true, nil }
		for name, f := range map[string]func(context.Context) error{
			"enter": func(ctx context.Context) error { _, err := w.Enter(ctx, set); return err },
			"reset": func(ctx context.Context) error { return w.ResetToApp(ctx, set) },
		} {
			testutil.CancelEverywhere(t, func(ctx *testutil.Fuse) error { return f(ctx) }, func(at int) {
				if last != [2]bool{d, r} {
					t.Fatalf("%v %s cancelled at %d: lines stay %v", w, name, at, last)
				}
			})
		}
	}
}
