package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/faronov/hwlab/internal/testutil"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/adiv5"
	"github.com/faronov/hwlab/internal/cortexm"
	"github.com/faronov/hwlab/internal/flashbackup"
	"github.com/faronov/hwlab/internal/ti/cc23xx"
	"github.com/faronov/hwlab/internal/ti/cc23xx/ccfg"
	"github.com/faronov/hwlab/internal/ti/cc23xx/service"
	"github.com/faronov/hwlab/plugins/xds110/xds"
)

type rig struct {
	sim *xds.Sim
	env *service.Env
	dir string
}

func newRig(t *testing.T, perm service.Perms) *rig {
	t.Helper()
	sim := xds.NewSimCC23xx()
	pr := xds.NewProbe(sim)
	if _, err := pr.Connect(); err != nil {
		t.Fatal(err)
	}
	tgt, err := adiv5.ConnectOptional(xds.NewSWDLink(pr), 0)
	if err != nil {
		t.Fatal(err)
	}
	pulse := func(_ context.Context, low time.Duration) error {
		if err := pr.SetSRST(false); err != nil {
			return err
		}
		time.Sleep(low)
		return pr.SetSRST(true)
	}
	s := cc23xx.New(tgt, cortexm.New(adiv5.Bus{T: tgt}), pulse)
	s.Timing = cc23xx.Timing{ResetLow: time.Millisecond, ResetWait: time.Millisecond, SACIWait: time.Second,
		ExitWait: 200 * time.Millisecond, AppStarted: 500 * time.Millisecond}
	dir := t.TempDir()
	return &rig{sim, &service.Env{S: s, Perm: perm, Dir: dir}, dir}
}

var all = service.Perms{Flash: true, Erase: true, ChipErase: true, CCFGWrite: true}

func (r *rig) call(t *testing.T, c, m string, a map[string]any) (map[string]any, error) {
	t.Helper()
	// Arguments reach the service JSON-decoded.
	var wire map[string]any
	if a != nil {
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &wire); err != nil {
			t.Fatal(err)
		}
	}
	return r.env.Invoke(context.Background(), c, m, wire)
}

func (r *rig) must(t *testing.T, c, m string, a map[string]any) map[string]any {
	t.Helper()
	res, err := r.call(t, c, m, a)
	if err != nil {
		t.Fatalf("%s.%s: %v", c, m, err)
	}
	return res
}

func wantCode(t *testing.T, err error, c codes.Code, prefix string) {
	t.Helper()
	if err == nil || status.Code(err) != c || !strings.Contains(err.Error(), prefix) {
		t.Fatalf("want %v %q, got %v", c, prefix, err)
	}
}

func (r *rig) run(t *testing.T) {
	t.Helper()
	if _, err := r.env.S.Reset(context.Background(), cc23xx.ResetPin, false); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) backup(t *testing.T) string {
	t.Helper()
	r.run(t)
	return r.must(t, "FlashProgramming", "backup", nil)["path"].(string)
}

func TestInSACIReadsAreRefused(t *testing.T) {
	r := newRig(t, all)
	_, err := r.call(t, "FlashProgramming", "read", map[string]any{"address": 0, "length": 16})
	wantCode(t, err, codes.FailedPrecondition, cc23xx.CodeSACIActive)
	info := r.must(t, "DebugProbe", "cc23xx_info", nil)
	if info["in_saci"] != true {
		t.Fatalf("%v", info)
	}
	if _, ok := info["ccfg"]; ok {
		t.Fatal("CCFG is not readable in SACI")
	}
}

func TestInfoReadVerifyBackup(t *testing.T) {
	r := newRig(t, service.Perms{})
	r.run(t)
	info := r.must(t, "FlashProgramming", "info", nil)
	g := info["geometry"].(map[string]any)
	if g["main_bytes"] != float64(512*1024) || g["sector_bytes"] != float64(2048) || info["ccfg"] == nil {
		t.Fatalf("%v", info)
	}
	rd := r.must(t, "FlashProgramming", "read", map[string]any{"address": "0x0", "length": 8})
	if len(rd["data"].(string)) != 16 {
		t.Fatalf("%v", rd)
	}
	_, err := r.call(t, "FlashProgramming", "read", map[string]any{"address": 0, "length": 5000})
	wantCode(t, err, codes.InvalidArgument, "needs path")
	// The CCFG is not part of MAIN.
	_, err = r.call(t, "FlashProgramming", "read", map[string]any{"address": ccfg.BaseAddr, "length": 16})
	wantCode(t, err, codes.InvalidArgument, cc23xx.CodeUnsafeRequest)
	ci := r.must(t, "FlashProgramming", "ccfg_info", nil)
	if strings.Contains(strings.ToLower(toJSON(ci)), "pwd_hash") {
		t.Fatal("password material leaked")
	}

	bk := r.must(t, "FlashProgramming", "backup", nil)
	p := bk["path"].(string)
	if bk["identical_reads"] != true || filepath.Dir(p) != r.dir {
		t.Fatalf("%v", bk)
	}
	for _, f := range []string{p, p + ".ccfg", p + ".json"} {
		st, err := os.Stat(f)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, st, err)
		}
	}
	img, _ := os.ReadFile(p)
	v := filepath.Join(r.dir, "same.bin")
	_ = os.WriteFile(v, img[:4096], 0o600)
	r.must(t, "FlashProgramming", "verify", map[string]any{"path": v, "address": 0})
	img[100] ^= 1
	_ = os.WriteFile(v, img[:4096], 0o600)
	_, err = r.call(t, "FlashProgramming", "verify", map[string]any{"path": v, "address": 0})
	wantCode(t, err, codes.DataLoss, cc23xx.CodeVerifyFailed)
}

func TestModifyingCallsAreGated(t *testing.T) {
	r := newRig(t, service.Perms{})
	bk := r.backup(t)
	img := filepath.Join(r.dir, "img.bin")
	_ = os.WriteFile(img, []byte{1, 2, 3, 4}, 0o600)
	for _, c := range []struct {
		m string
		a map[string]any
	}{
		{"erase", map[string]any{"confirm": service.TokEraseChip, "backup": bk}},
		{"program", map[string]any{"path": img, "address": 0, "confirm": service.TokProgram, "backup": bk}},
		{"restore", map[string]any{"path": bk, "confirm": service.TokRestore, "security_ack": service.TokSecurity}},
	} {
		_, err := r.call(t, "FlashProgramming", c.m, c.a)
		wantCode(t, err, codes.PermissionDenied, cc23xx.CodePermissionDenied)
	}
	// Each permission is needed on its own.
	for _, p := range []service.Perms{{Erase: true, ChipErase: true}, {Flash: true, ChipErase: true}, {Flash: true, Erase: true}} {
		r.env.Perm = p
		_, err := r.call(t, "FlashProgramming", "erase", map[string]any{"confirm": service.TokEraseChip, "backup": bk})
		wantCode(t, err, codes.PermissionDenied, cc23xx.CodePermissionDenied)
	}
	r.env.Perm = all
	_, err := r.call(t, "FlashProgramming", "erase", map[string]any{"confirm": "yes", "backup": bk})
	wantCode(t, err, codes.PermissionDenied, "erase-entire-chip")
	_, err = r.call(t, "FlashProgramming", "erase", map[string]any{"confirm": service.TokEraseChip})
	wantCode(t, err, codes.PermissionDenied, "verified full backup")
	_, err = r.call(t, "FlashProgramming", "erase", map[string]any{"confirm": service.TokEraseChip, "backup": filepath.Join(r.dir, "missing.bin")})
	wantCode(t, err, codes.FailedPrecondition, "backup")
	// Nothing above touched the flash.
	r.must(t, "FlashProgramming", "verify", map[string]any{"path": bk, "address": 0})
}

func TestTamperedBackupIsRefused(t *testing.T) {
	r := newRig(t, all)
	bk := r.backup(t)
	b, _ := os.ReadFile(bk)
	b[0] ^= 1
	_ = os.WriteFile(bk, b, 0o600)
	_, err := r.call(t, "FlashProgramming", "erase", map[string]any{"confirm": service.TokEraseChip, "backup": bk})
	wantCode(t, err, codes.FailedPrecondition, "SHA-256")
}

func TestEraseThenRestoreFromSACI(t *testing.T) {
	r := newRig(t, all)
	bk := r.backup(t)
	orig, _ := os.ReadFile(bk)
	res := r.must(t, "FlashProgramming", "erase", map[string]any{"confirm": service.TokEraseChip, "backup": bk})
	if res["erased"] != true || res["state"] != "saci" || !strings.Contains(res["retain_policy"].(string), "retain mask") {
		t.Fatalf("%v", res)
	}
	// The erased device waits in SACI and cannot be read or backed up.
	_, err := r.call(t, "FlashProgramming", "backup", nil)
	wantCode(t, err, codes.FailedPrecondition, cc23xx.CodeSACIActive)
	// A second erase on a blank device is a no-op.
	res = r.must(t, "FlashProgramming", "erase", map[string]any{"confirm": service.TokEraseChip, "backup": bk})
	if res["already_blank"] != true {
		t.Fatalf("%v", res)
	}
	res = r.must(t, "FlashProgramming", "restore", map[string]any{"path": bk, "confirm": service.TokRestore, "security_ack": service.TokSecurity})
	if res["restored"] != true || res["already_matched"] != false || res["main_verified"] != true || res["ccfg_verified"] != true {
		t.Fatalf("%v", res)
	}
	got := r.must(t, "FlashProgramming", "read", map[string]any{"address": 0, "length": 4096})
	if got["data"] == "" {
		t.Fatal("no data")
	}
	nb := r.must(t, "FlashProgramming", "backup", map[string]any{"dir": filepath.Join(r.dir, "second")})
	again, _ := os.ReadFile(nb["path"].(string))
	if !bytes.Equal(again, orig) {
		t.Fatal("flash differs after restore")
	}
	// Restoring a device that already matches changes nothing.
	res = r.must(t, "FlashProgramming", "restore", map[string]any{"path": bk, "confirm": service.TokRestore, "security_ack": service.TokSecurity})
	if res["already_matched"] != true {
		t.Fatalf("%v", res)
	}
}

func TestProgramMergesOverBackupAndKeepsCCFG(t *testing.T) {
	r := newRig(t, all)
	bk := r.backup(t)
	orig, _ := os.ReadFile(bk)
	img := bytes.Repeat([]byte{0xA5, 0x5A, 0x12, 0x34}, 1000)
	path := filepath.Join(r.dir, "new.bin")
	_ = os.WriteFile(path, img, 0o600)
	const at = 0x2000
	_, err := r.call(t, "FlashProgramming", "program", map[string]any{"path": path, "address": at, "confirm": "no", "backup": bk})
	wantCode(t, err, codes.PermissionDenied, service.TokProgram)
	_, err = r.call(t, "FlashProgramming", "program", map[string]any{"path": path, "address": 0x7FFF0, "confirm": service.TokProgram, "backup": bk})
	wantCode(t, err, codes.OutOfRange, "does not fit")
	res := r.must(t, "FlashProgramming", "program", map[string]any{"path": path, "address": at, "confirm": service.TokProgram, "backup": bk})
	if res["merged_over"] != "backup" || res["ccfg_changed"] != false || res["main_verified"] != true || res["ccfg_verified"] != true {
		t.Fatalf("%v", res)
	}
	want := append([]byte(nil), orig...)
	copy(want[at:], img)
	nb := r.must(t, "FlashProgramming", "backup", map[string]any{"dir": filepath.Join(r.dir, "after")})
	got, _ := os.ReadFile(nb["path"].(string))
	if !bytes.Equal(got, want) {
		t.Fatal("flash is not the backup with the image merged over it")
	}
	oc, _ := os.ReadFile(bk + ".ccfg")
	nc, _ := os.ReadFile(nb["path"].(string) + ".ccfg")
	if !bytes.Equal(oc, nc) {
		t.Fatal("the CCFG changed")
	}
	// The old backup no longer matches the flash: a second program is refused.
	_, err = r.call(t, "FlashProgramming", "program", map[string]any{"path": path, "address": at, "confirm": service.TokProgram, "backup": bk})
	wantCode(t, err, codes.FailedPrecondition, "does not match")
	// Restoring the old backup brings the original back.
	r.must(t, "FlashProgramming", "restore", map[string]any{"path": bk, "confirm": service.TokRestore, "security_ack": service.TokSecurity})
	nb = r.must(t, "FlashProgramming", "backup", map[string]any{"dir": filepath.Join(r.dir, "third")})
	got, _ = os.ReadFile(nb["path"].(string))
	if !bytes.Equal(got, orig) {
		t.Fatal("restore did not bring the original back")
	}
}

func TestProgramFailureReportsRecovery(t *testing.T) {
	r := newRig(t, all)
	bk := r.backup(t)
	path := filepath.Join(r.dir, "new.bin")
	_ = os.WriteFile(path, bytes.Repeat([]byte{1}, 4096), 0o600)
	r.sim.CC23xx().SACI.ProtectedSectors[1] = true
	_, err := r.call(t, "FlashProgramming", "program", map[string]any{"path": path, "address": 0x800, "confirm": service.TokProgram, "backup": bk})
	if err == nil || !strings.Contains(err.Error(), "restore it with FlashProgramming.restore path="+bk) || status.Code(err) != codes.DataLoss {
		t.Fatalf("%v", err)
	}
	r.sim.CC23xx().SACI.ProtectedSectors[1] = false
	r.must(t, "FlashProgramming", "restore", map[string]any{"path": bk, "confirm": service.TokRestore, "security_ack": service.TokSecurity})
}

func TestCCFGProgramGates(t *testing.T) {
	r := newRig(t, all)
	bk := r.backup(t)
	cur, _ := os.ReadFile(bk + ".ccfg")
	path := filepath.Join(r.dir, "ccfg.bin")

	// A change in an undocumented/security field.
	mod := append([]byte(nil), cur...)
	mod[0x100] ^= 0xFF
	if err := ccfg.Finalize(mod); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(path, mod, 0o600)
	dry := r.must(t, "FlashProgramming", "ccfg_program", map[string]any{"path": path, "backup": bk, "dry_run": true})
	if dry["security_relevant"] != true || len(dry["changes"].([]any)) == 0 {
		t.Fatalf("%v", dry)
	}
	args := map[string]any{"path": path, "backup": bk, "confirm": service.TokCCFG}
	r.env.Perm.CCFGWrite = false
	_, err := r.call(t, "FlashProgramming", "ccfg_program", args)
	wantCode(t, err, codes.PermissionDenied, "allow_ccfg_write")
	r.env.Perm.CCFGWrite = true
	_, err = r.call(t, "FlashProgramming", "ccfg_program", args)
	wantCode(t, err, codes.PermissionDenied, service.TokSecurity)

	// A CCFG with broken CRCs is never written.
	bad := append([]byte(nil), mod...)
	bad[0x7FC] ^= 1
	_ = os.WriteFile(path, bad, 0o600)
	_, err = r.call(t, "FlashProgramming", "ccfg_program", map[string]any{"path": path, "backup": bk, "dry_run": true})
	wantCode(t, err, codes.FailedPrecondition, cc23xx.CodeCCFGInvalid)
	_ = os.WriteFile(path, cur[:100], 0o600)
	_, err = r.call(t, "FlashProgramming", "ccfg_program", map[string]any{"path": path, "backup": bk, "dry_run": true})
	wantCode(t, err, codes.InvalidArgument, "2048")

	// An image that forbids chip erase can never be recovered.
	lock := append([]byte(nil), cur...)
	lock[0x18+1] &^= 0xF0
	if err := ccfg.Finalize(lock); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(path, lock, 0o600)
	_, err = r.call(t, "FlashProgramming", "ccfg_program", map[string]any{"path": path, "backup": bk, "confirm": service.TokCCFG, "security_ack": service.TokSecurity})
	wantCode(t, err, codes.PermissionDenied, "forbids chip erase")
	// Nothing was erased by the refusals.
	r.must(t, "FlashProgramming", "verify", map[string]any{"path": bk, "address": 0})

	// The acknowledged, safe change goes through and is verified.
	_ = os.WriteFile(path, mod, 0o600)
	args["security_ack"] = service.TokSecurity
	res := r.must(t, "FlashProgramming", "ccfg_program", args)
	if res["ccfg_changed"] != true || res["ccfg_verified"] != true || res["main_verified"] != true {
		t.Fatalf("%v", res)
	}
	got := r.must(t, "FlashProgramming", "ccfg_info", nil)
	if got["sha256"] == "" {
		t.Fatal("no sha")
	}
	// Restoring the original brings the CCFG back too.
	r.must(t, "FlashProgramming", "restore", map[string]any{"path": bk, "confirm": service.TokRestore, "security_ack": service.TokSecurity})
	ci, _ := r.sim.CC23xx().SACI.CCFG, 0
	if !bytes.Equal(ci, cur) {
		t.Fatal("restore did not bring the CCFG back")
	}
}

func TestSACIControl(t *testing.T) {
	r := newRig(t, all)
	r.run(t)
	_, err := r.call(t, "DebugProbe", "saci_enter", nil)
	wantCode(t, err, codes.PermissionDenied, service.TokSACI)
	res := r.must(t, "DebugProbe", "saci_enter", map[string]any{"confirm": service.TokSACI, "via": "nreset"})
	if res["saci_active"] != true {
		t.Fatalf("%v", res)
	}
	st := r.must(t, "DebugProbe", "saci_status", nil)
	if st["saci_active"] != true || st["ahb_ap_available"] != false {
		t.Fatalf("%v", st)
	}
	_, err = r.call(t, "DebugProbe", "saci_exit", map[string]any{"mode": "bogus"})
	wantCode(t, err, codes.InvalidArgument, "mode")
	ex := r.must(t, "DebugProbe", "saci_exit", map[string]any{"mode": "reset-halt"})
	if ex["halted"] != true || ex["at_reset_handler"] != true {
		t.Fatalf("%v", ex)
	}
}

func toJSON(m map[string]any) string {
	var b strings.Builder
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				b.WriteString(k + " ")
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(m)
	return b.String()
}

// xds110 declares mode/address/length for its cJTAG side; over SWD the same
// call used to ignore them and erase the whole chip.
func TestEraseRefusesARange(t *testing.T) {
	r := newRig(t, all)
	bk := r.backup(t)
	for _, a := range []map[string]any{{"address": "0x2000", "length": 2048}, {"mode": "region"}} {
		a["confirm"], a["backup"] = service.TokEraseChip, bk
		_, err := r.call(t, "FlashProgramming", "erase", a)
		wantCode(t, err, codes.InvalidArgument, "nothing was done")
	}
	r.run(t)
	r.must(t, "FlashProgramming", "read", map[string]any{"address": 0, "length": 16})
}

func (r *rig) restoreErr(t *testing.T, a map[string]any, c codes.Code, text string) {
	t.Helper()
	a["confirm"] = service.TokRestore
	_, err := r.call(t, "FlashProgramming", "restore", a)
	wantCode(t, err, c, text)
}

func newCCFG(t *testing.T, cur []byte, at int, v byte) []byte {
	t.Helper()
	b := append([]byte(nil), cur...)
	b[at] ^= v
	if err := ccfg.Finalize(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// The CCFG is part of the state: with an unchanged MAIN the second backup used
// to overwrite the first one's CCFG, and so did another board's.
func TestBackupsWithEqualMainDoNotReplaceEachOther(t *testing.T) {
	r := newRig(t, all)
	first := r.backup(t)
	cc, _ := os.ReadFile(first + ".ccfg")
	copy(r.sim.CC23xx().SACI.CCFG, newCCFG(t, cc, 0x100, 0xFF))
	second := r.backup(t)
	other := newRig(t, all)
	other.env.Dir = r.dir
	other.sim.CC23xx().SACI.DieID[3]++
	third := other.backup(t)
	if first == second || first == third || second == third {
		t.Fatalf("%s\n%s\n%s", first, second, third)
	}
	if b, _ := os.ReadFile(first + ".ccfg"); !bytes.Equal(b, cc) {
		t.Fatal("the original CCFG was overwritten")
	}
	if again := r.must(t, "FlashProgramming", "backup", nil); again["path"] != second || again["already_present"] != true || again["restarted"] != true {
		t.Fatalf("%v", again)
	}
	for _, p := range []string{first, second, third} {
		if _, err := service.LoadBackup(p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRestoreNeedsTheCCFGPermissions(t *testing.T) {
	r := newRig(t, all)
	bk := r.backup(t)
	cc, _ := os.ReadFile(bk + ".ccfg")
	other := newCCFG(t, cc, 0x100, 0xFF)
	copy(r.sim.CC23xx().SACI.CCFG, other)
	r.run(t)
	r.env.Perm.CCFGWrite = false
	r.restoreErr(t, map[string]any{"path": bk, "security_ack": service.TokSecurity}, codes.PermissionDenied, "missing: allow_ccfg_write")
	// Both flags are named at once, with the reason.
	for _, want := range []string{"allow_ccfg_write=true", service.TokSecurity, "missing: both", "security-relevant fields"} {
		r.restoreErr(t, map[string]any{"path": bk}, codes.PermissionDenied, want)
	}
	r.env.Perm.CCFGWrite = true
	r.restoreErr(t, map[string]any{"path": bk}, codes.PermissionDenied, "missing: security_ack")
	if !bytes.Equal(r.sim.CC23xx().SACI.CCFG, other) {
		t.Fatal("the CCFG changed")
	}
	// MAIN alone needs neither: the CCFG stays what it is.
	bk = r.backup(t)
	img := filepath.Join(r.dir, "img.bin")
	_ = os.WriteFile(img, bytes.Repeat([]byte{1, 2}, 100), 0o600)
	r.env.Perm.CCFGWrite = false
	r.must(t, "FlashProgramming", "program", map[string]any{"path": img, "address": 0x2000, "confirm": service.TokProgram, "backup": bk})
	r.must(t, "FlashProgramming", "restore", map[string]any{"path": bk, "confirm": service.TokRestore})
	// Into an erased device both restore and program install a CCFG.
	r.must(t, "FlashProgramming", "erase", map[string]any{"confirm": service.TokEraseChip, "backup": bk})
	r.restoreErr(t, map[string]any{"path": bk, "security_ack": service.TokSecurity}, codes.PermissionDenied, "allow_ccfg_write")
	_, err := r.call(t, "FlashProgramming", "program", map[string]any{"path": img, "address": 0x2000, "confirm": service.TokProgram, "backup": bk})
	wantCode(t, err, codes.PermissionDenied, "allow_ccfg_write")
	r.env.Perm.CCFGWrite = true
	r.must(t, "FlashProgramming", "restore", map[string]any{"path": bk, "confirm": service.TokRestore, "security_ack": service.TokSecurity})
}

var yes = map[string]any{"confirm_clone": flashbackup.CloneToken, "security_ack": service.TokSecurity}

func with(a, extra map[string]any) map[string]any {
	out := maps.Clone(a)
	maps.Copy(out, extra)
	return out
}

func TestRestoreIntoAnotherDeviceIsAConfirmedClone(t *testing.T) {
	donor := newRig(t, all)
	bk := donor.backup(t)
	r := newRig(t, all)
	s := r.sim.CC23xx().SACI
	s.DieID[0]++
	s.Flash[0x3000] ^= 0xFF
	mine, ccfgMine := bytes.Clone(s.Flash), bytes.Clone(s.CCFG)
	r.run(t)
	img := filepath.Join(r.dir, "img.bin")
	_ = os.WriteFile(img, []byte{1, 2}, 0o600)
	for m, a := range map[string]map[string]any{
		"erase":   {"confirm": service.TokEraseChip, "backup": bk},
		"program": {"path": img, "address": 0, "confirm": service.TokProgram, "backup": bk},
	} {
		_, err := r.call(t, "FlashProgramming", m, a)
		wantCode(t, err, codes.FailedPrecondition, "another chip")
	}
	r.restoreErr(t, map[string]any{"path": bk}, codes.FailedPrecondition, "confirm_clone")
	if !bytes.Equal(s.Flash, mine) {
		t.Fatal("a refused call changed the flash")
	}

	// The connected chip is saved without its application running in between.
	// The refused restore left it in SACI, the next one starts from there.
	for _, running := range []bool{false, true} {
		if running {
			r.run(t)
		}
		starts := r.sim.CC23xx().AppStarts
		res := r.must(t, "FlashProgramming", "restore", with(yes, map[string]any{"path": bk, "confirm": service.TokRestore, "reset": "none"}))
		own, err := service.LoadBackup(res["receiver_backup"].(string))
		if err != nil || res["cloned"] != true || !bytes.Equal(own.Main, mine) || !bytes.Equal(own.CCFG, ccfgMine) || r.sim.CC23xx().AppStarts != starts {
			t.Fatalf("%v %v", res, err)
		}
		r.must(t, "FlashProgramming", "restore", map[string]any{"path": own.Path, "confirm": service.TokRestore, "security_ack": service.TokSecurity})
		if !bytes.Equal(s.Flash, mine) {
			t.Fatal("the way back")
		}
	}

	// A clone that fails names what it saved; the half-programmed chip cannot
	// be read any more, and the restore is the way out all the same.
	r.run(t)
	s.ProtectedSectors[1] = true
	_, err := r.call(t, "FlashProgramming", "restore", with(yes, map[string]any{"path": bk, "confirm": service.TokRestore}))
	wantCode(t, err, codes.DataLoss, "What the chip held before is in ")
	s.ProtectedSectors[1] = false
	res := r.must(t, "FlashProgramming", "restore", with(yes, map[string]any{"path": bk, "confirm": service.TokRestore}))
	if res["receiver_backup"] != "" || !strings.Contains(res["receiver_note"].(string), "CCFG is erased") {
		t.Fatalf("%v", res)
	}
}

// A backup of an earlier version has no die id: it loads, still serves as the
// backup= of a change, and restores with the token, also when that change
// stopped halfway.
func TestOldBackupsStayUsable(t *testing.T) {
	r := newRig(t, all)
	p := r.backup(t)
	orig := bytes.Clone(r.sim.CC23xx().SACI.Flash)
	var doc map[string]any
	b, _ := os.ReadFile(p + ".json")
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"identity", "regions", "key"} {
		delete(doc, k)
	}
	b, _ = json.Marshal(doc)
	if err := os.WriteFile(p+".json", b, 0o600); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(r.dir, "img.bin")
	_ = os.WriteFile(img, []byte{1, 2}, 0o600)
	prog := map[string]any{"path": img, "address": 0x3000, "confirm": service.TokProgram, "backup": p}
	r.sim.CC23xx().SACI.ProtectedSectors[6] = true
	_, err := r.call(t, "FlashProgramming", "program", prog)
	wantCode(t, err, codes.DataLoss, "restore")
	r.sim.CC23xx().SACI.ProtectedSectors[6] = false
	r.restoreErr(t, map[string]any{"path": p, "security_ack": service.TokSecurity}, codes.FailedPrecondition, "earlier version")
	r.must(t, "FlashProgramming", "restore", with(yes, map[string]any{"path": p, "confirm": service.TokRestore}))
	if !bytes.Equal(r.sim.CC23xx().SACI.Flash, orig) {
		t.Fatal("not restored")
	}
	// Into an erased device program takes a CCFG only from its own backup.
	r.must(t, "FlashProgramming", "erase", map[string]any{"confirm": service.TokEraseChip, "backup": p})
	_, err = r.call(t, "FlashProgramming", "program", with(prog, map[string]any{"security_ack": service.TokSecurity}))
	wantCode(t, err, codes.FailedPrecondition, "confirm_clone")
}

// A CCFG that hwlab could not get past again is no way back: no erase with
// such a backup, and it is never written, except into the chip it came from
// when that one has lost it.
func TestACCFGWithoutAWayBack(t *testing.T) {
	for name, at := range map[string]int{"chip erase": 0x19, "program": 0x1A, "verify": 0x1A} {
		r := newRig(t, all)
		s := r.sim.CC23xx().SACI
		mask := byte(0xF0)
		if name == "program" {
			mask = 0x0F
		}
		open := bytes.Clone(s.CCFG)
		s.CCFG[at] &^= mask
		if err := ccfg.Finalize(s.CCFG); err != nil {
			t.Fatal(err)
		}
		bk := r.backup(t)
		_, err := r.call(t, "FlashProgramming", "erase", map[string]any{"confirm": service.TokEraseChip, "backup": bk})
		wantCode(t, err, codes.PermissionDenied, "forbids")
		copy(s.CCFG, open)
		r.run(t)
		r.restoreErr(t, with(yes, map[string]any{"path": bk}), codes.PermissionDenied, "forbids")
		// Another tool erased the chip.
		for i := range s.CCFG {
			s.CCFG[i] = 0xFF
		}
		s.CCFGValid = false
		r.restoreErr(t, map[string]any{"path": bk}, codes.PermissionDenied, "missing: security_ack")
		res := r.must(t, "FlashProgramming", "restore", map[string]any{"path": bk, "confirm": service.TokRestore, "security_ack": service.TokSecurity})
		if !strings.Contains(res["ccfg_note"].(string), "cannot change this chip again") {
			t.Fatalf("%s: %v", name, res)
		}
		s.DieID[2]++
		r.restoreErr(t, with(yes, map[string]any{"path": bk}), codes.PermissionDenied, "")
	}
}

// Two debug bytes are in no decoded field: a CCFG that differs only there is
// another one, and nobody knows what it changes.
func TestCCFGIsComparedByteByByte(t *testing.T) {
	r := newRig(t, all)
	bk := r.backup(t)
	s := r.sim.CC23xx().SACI
	copy(s.CCFG, newCCFG(t, s.CCFG, 0x7D2, 0x01))
	r.run(t)
	r.restoreErr(t, map[string]any{"path": bk}, codes.PermissionDenied, "missing: security_ack")
}

// A die id that cannot be read is an error, not a chip without one: the token
// for an unknown chip does not help.
func TestAnUnreadableDieIDIsAnError(t *testing.T) {
	r := newRig(t, all)
	bk := r.backup(t)
	s := r.sim.CC23xx().SACI
	s.NoDieID = true
	before := bytes.Clone(s.Flash)
	for _, c := range []struct {
		m string
		a map[string]any
	}{ // the last two leave the device in SACI
		{"backup", nil},
		{"restore", map[string]any{"path": bk, "confirm": service.TokRestore, "confirm_clone": flashbackup.CloneToken}},
		{"erase", map[string]any{"confirm": service.TokEraseChip, "backup": bk}},
	} {
		if _, err := r.call(t, "FlashProgramming", c.m, c.a); err == nil || !strings.Contains(err.Error(), "die id") || !bytes.Equal(s.Flash, before) {
			t.Fatalf("%s: %v", c.m, err)
		}
	}
}

func TestNoBackupWithoutTheCfgAPID(t *testing.T) {
	r := newRig(t, all)
	r.run(t)
	r.sim.CC23xx().NoCfgID = true
	if _, err := r.call(t, "FlashProgramming", "backup", nil); err == nil || !strings.Contains(err.Error(), "CFG-AP device id") {
		t.Fatalf("%v", err)
	}
	if ents, _ := os.ReadDir(r.dir); len(ents) != 0 {
		t.Fatalf("stored %v", ents)
	}
}

// SACI waits for the debugger: a cancelled reset must not leave the device there.
func TestCancelledResetStartsTheApplication(t *testing.T) {
	r := newRig(t, all)
	r.run(t)
	testutil.CancelEverywhere(t, func(ctx *testutil.Fuse) error {
		_, err := r.env.S.Reset(ctx, cc23xx.ResetPin, false)
		return err
	}, func(at int) {
		if st, err := r.env.S.ReadBootStatus(context.Background()); err != nil || st.SACI {
			t.Fatalf("cancelled at %d: %+v %v", at, st, err)
		}
	})
}
