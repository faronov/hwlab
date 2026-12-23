package device

import (
	"strings"
	"testing"

	"github.com/faronov/hwlab/internal/apperr"
)

func TestSelectNameMustBeUniqueButSerialAlwaysWins(t *testing.T) {
	devs := []Device{
		{ID: "jlink/111", PluginID: "jlink", LocalID: "111", Serial: "111", Name: "J-Link"},
		{ID: "jlink/222", PluginID: "jlink", LocalID: "222", Serial: "222", Name: "J-Link"},
		{ID: "uart/x", PluginID: "uart", LocalID: "x", Name: "J-Link"},
	}
	if _, err := Select(devs, "jlink", "J-Link"); err == nil {
		t.Fatal("a name shared by two probes must be ambiguous")
	}
	if _, err := Select(devs, "jlink", ""); err == nil {
		t.Fatal("empty selector with two probes must fail")
	}
	for _, sel := range []string{"222", "jlink/222"} {
		d, err := Select(devs, "jlink", sel)
		if err != nil || d.LocalID != "222" {
			t.Fatalf("%s: %+v %v", sel, d, err)
		}
	}
	if d, err := Select(devs, "uart", "J-Link"); err != nil || d.LocalID != "x" {
		t.Fatalf("unique name in its own plugin: %+v %v", d, err)
	}
	if _, err := Select(devs, "jlink", "333"); err == nil {
		t.Fatal("unknown serial must fail")
	}
}

func wantAmbiguous(t *testing.T, err error, ids ...string) {
	t.Helper()
	if c, _ := apperr.CodeOf(err); c != apperr.Ambiguous {
		t.Fatalf("want AMBIGUOUS_DEVICE, got %v", err)
	}
	for _, id := range ids {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("%q does not list %s", err, id)
		}
	}
}

// Two probes with one serial are never chosen between silently.
func TestSharedSerialIsAmbiguous(t *testing.T) {
	devs := []Device{
		{ID: "stlink/0483:3748@1-1", PluginID: "stlink", LocalID: "0483:3748@1-1", Serial: "CLONE"},
		{ID: "stlink/0483:3748@1-2", PluginID: "stlink", LocalID: "0483:3748@1-2", Serial: "CLONE"},
	}
	_, err := Select(devs, "stlink", "CLONE")
	wantAmbiguous(t, err, devs[0].ID, devs[1].ID)
	for _, sel := range []string{devs[1].ID, devs[1].LocalID} {
		if d, err := Select(devs, "stlink", sel); err != nil || d.ID != devs[1].ID {
			t.Errorf("%s: %+v %v", sel, d, err)
		}
	}
	// One device's id is another one's serial.
	devs[0].LocalID, devs[0].ID = "CLONE", "stlink/CLONE"
	_, err = Select(devs, "stlink", "CLONE")
	wantAmbiguous(t, err, devs[0].ID, devs[1].ID)
	if d, err := Select(devs, "stlink", "stlink/CLONE"); err != nil || d.ID != "stlink/CLONE" {
		t.Errorf("full id: %+v %v", d, err)
	}
	// A plugin that reports two devices under one id.
	_, err = Select([]Device{devs[0], devs[0]}, "stlink", "stlink/CLONE")
	wantAmbiguous(t, err, "same id")
}

// An identity read earlier is a guess: it finds the device only when nothing
// current matches and marks the result.
func TestLastSeenIdentityBecomesAnExpectation(t *testing.T) {
	seen := &LastSeen{Identity: "00:15:8D:00:01:02:03:04", Time: "2026-01-02T03:04:05Z"}
	devs := []Device{
		{ID: "jn516x/a", PluginID: "jn516x", LocalID: "a", LastSeen: seen},
		{ID: "jn516x/b", PluginID: "jn516x", LocalID: "b", Serial: "B"},
	}
	d, err := Select(devs, "jn516x", "00158d0001020304")
	if err != nil || d.LocalID != "a" || d.Expect != seen.Identity || d.RequireLive("a capture") == nil {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = Select(devs, "jn516x", "a"); err != nil || d.Expect != "" || d.RequireLive("a capture") != nil {
		t.Errorf("by id: %+v %v", d, err)
	}
	devs[1].Serial = "00158d0001020304"
	if d, err = Select(devs, "jn516x", "00158d0001020304"); err != nil || d.LocalID != "b" || d.Expect != "" {
		t.Errorf("a current serial wins: %+v %v", d, err)
	}
	devs[1].Serial, devs[1].LastSeen = "", seen
	_, err = Select(devs, "jn516x", "00158d0001020304")
	wantAmbiguous(t, err, "jn516x/a", "jn516x/b")
}
