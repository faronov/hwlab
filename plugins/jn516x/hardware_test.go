//go:build hardware

package jn516xplugin

import (
	"context"
	"os"
	"testing"
)

// TestHWIdentify enters the bootloader of the module on HWLAB_JN516X_DEVICE
// (a discovered id, e.g. cp210x-<serial>), identifies it, reads the first
// flash bytes and resets it back into the application. HWLAB_JN516X_CONFIG
// may name the entry as bsl_entry[/circuit] (e.g. manual, rts-dtr/crossed);
// with HWLAB_JN516X_BACKUP_DIR it also takes a verified full backup.
// Read-only: no erase or write is sent.
//
//	HWLAB_JN516X_DEVICE=cp210x-... go test -tags hardware -count=1 -v ./plugins/jn516x/ -run TestHW
func TestHWIdentify(t *testing.T) {
	id := os.Getenv("HWLAB_JN516X_DEVICE")
	if id == "" {
		t.Skip("HWLAB_JN516X_DEVICE not set")
	}
	cfg := map[string]any{}
	if s := os.Getenv("HWLAB_JN516X_CONFIG"); s != "" {
		w, err := parseWiring(s, defaultWiring)
		if err != nil {
			t.Fatal(err)
		}
		cfg["bsl_entry"], cfg["entry_circuit"] = string(w.Entry), string(w.Circuit)
		if !w.Entry.Wired() {
			cfg["manual_wait_ms"] = float64(30000)
		}
	}
	p := New()
	if err := p.OpenDevice(context.Background(), id, cfg); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.CloseDevice(context.Background(), id) }()
	t.Logf("info: %v", must(t, p, id, "FlashProgramming.info", nil))
	t.Logf("read: %v", must(t, p, id, "FlashProgramming.read", map[string]any{"length": float64(64)}))
	if dir := os.Getenv("HWLAB_JN516X_BACKUP_DIR"); dir != "" {
		t.Logf("backup: %v", must(t, p, id, "FlashProgramming.backup", map[string]any{"dir": dir}))
	}
	t.Logf("reset: %v", must(t, p, id, "FlashProgramming.reset", nil))
}
