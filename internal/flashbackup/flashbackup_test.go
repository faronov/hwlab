package flashbackup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type manifest struct {
	Format     string `json:"format"`
	File       string `json:"file"`
	CreatedUTC string `json:"created_utc"`
	SizeBytes  int    `json:"size_bytes"`
	SHA256     string `json:"sha256"`
	SecondRead string `json:"second_read_sha256"`
	Meta
}

func set(uid string, main, cfg []byte) (Set, *manifest) {
	return Set{Prefix: "t-flash", Chip: Chip{Kind: "T1", Geometry: "4K", UID: uid, Source: "register"},
			Regions: []Region{{Name: "main", Data: main, SecondRead: sum(main)}, {Name: "cfg", Suffix: ".cfg", Data: cfg, SecondRead: sum(cfg)}}},
		&manifest{Format: "t/1", SizeBytes: len(main), SHA256: sum(main), SecondRead: sum(main)}
}

func publish(t *testing.T, dir string, s Set, m *manifest) (string, bool) {
	t.Helper()
	p, reused, err := s.Publish(dir, m)
	if err != nil {
		t.Fatal(err)
	}
	return p, reused
}

// edit changes the published manifest.
func edit(t *testing.T, path string, f func(map[string]any)) {
	t.Helper()
	b, _ := os.ReadFile(path + ".json")
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	f(doc)
	b, _ = json.Marshal(doc)
	if err := os.WriteFile(path+".json", b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The key covers the chip and every region: a changed configuration sector or
// another board with the same firmware is another backup, never the same file.
func TestEveryStateHasItsOwnBackup(t *testing.T) {
	dir := t.TempDir()
	seen := map[string]bool{}
	for _, c := range []struct{ uid, main, cfg string }{{"AA:01", "main", "cfg"}, {"AA:01", "main", "cfg2"}, {"AA:02", "main", "cfg"}, {"", "main", "cfg"}, {"AA:01", "main2", "cfg"}} {
		s, m := set(c.uid, []byte(c.main), []byte(c.cfg))
		p, reused := publish(t, dir, s, m)
		if seen[p] || reused || filepath.Base(p) != s.Name() {
			t.Fatalf("%v stored as %s (reused %v)", c, p, reused)
		}
		// The caller gets the manifest that is on the disk.
		if m.File != s.Name() || m.CreatedUTC == "" || m.Chip == nil || m.Key == "" {
			t.Fatalf("returned manifest %+v", m)
		}
		seen[p] = true
	}
	for p := range seen {
		var m manifest
		data, meta, err := Load(p, &m)
		if err != nil || m.Format != "t/1" || !strings.HasPrefix(string(data["cfg"]), "cfg") || string(data["main"]) != string(data[""]) || meta.Chip == nil {
			t.Fatalf("%s: %q %+v %v", p, data, m, err)
		}
		for _, f := range []string{p, p + ".cfg", p + ".json"} {
			if st, err := os.Stat(f); err != nil || st.Mode().Perm() != 0o600 {
				t.Fatalf("%s: %v %v", f, st, err)
			}
		}
	}
}

func TestPublishNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	s, m := set("01", []byte("main"), []byte("cfg"))
	p, _ := publish(t, dir, s, m)
	before, _ := os.ReadFile(p + ".json")
	if _, reused := publish(t, dir, s, m); !reused {
		t.Fatal("the same state was stored again")
	}
	if after, _ := os.ReadFile(p + ".json"); string(after) != string(before) {
		t.Fatal("the manifest was rewritten")
	}
	// An interrupted publication left no manifest: it is completed.
	if err := os.Remove(p + ".json"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(p, &manifest{}); err == nil {
		t.Fatal("a backup without a manifest loads")
	}
	publish(t, dir, s, m)
	// A damaged file or manifest is reported, not reused and not replaced.
	good, _ := os.ReadFile(p + ".json")
	edit(t, p, func(d map[string]any) { d["regions"] = []any{} })
	if _, _, err := s.Publish(dir, m); err == nil {
		t.Fatal("a damaged manifest was taken for a good one")
	}
	if err := os.WriteFile(p+".json", good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p+".cfg", []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Publish(dir, m); err == nil {
		t.Fatal("a damaged region was taken for a good one")
	}
	if b, _ := os.ReadFile(p + ".cfg"); string(b) != "bad" {
		t.Fatal("the file was overwritten")
	}
}

func TestDisagreeingReadsStoreNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	s, m := set("01", []byte("main"), []byte("cfg"))
	s.Regions[1].SecondRead = sum([]byte("cfg2"))
	if _, _, err := s.Publish(dir, m); err == nil {
		t.Fatal("stored")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("something was stored")
	}
}

// A backup has all fields of the store or none (an earlier version).
func TestOldAndDamagedManifests(t *testing.T) {
	fields := []string{"identity", "regions", "key"}
	for mask := range 8 {
		s, m := set("01", []byte("main"), []byte("cfg"))
		p, _ := publish(t, t.TempDir(), s, m)
		edit(t, p, func(d map[string]any) {
			for i, f := range fields {
				if mask>>i&1 != 0 {
					delete(d, f)
				}
			}
		})
		data, meta, err := Load(p, &manifest{})
		switch {
		case mask == 0 || mask == 7:
			if err != nil || string(data[""]) != "main" || (meta.Chip == nil) != (mask == 7) {
				t.Errorf("mask %d: %q %+v %v", mask, data, meta, err)
			}
		case err == nil:
			t.Errorf("a manifest without %d of the three fields loads", mask)
		}
	}
}

func TestWhichChipABackupIsFor(t *testing.T) {
	live := Chip{Kind: "T1", Geometry: "4K", UID: "AA:BB:01", Source: "register"}
	chip := func(kind, geometry, uid string) Chip {
		return Chip{Kind: kind, Geometry: geometry, UID: uid, Source: "register"}
	}
	yes := map[string]any{"confirm_clone": CloneToken}
	for name, c := range map[string]struct {
		backup, live Chip
		change       bool // serves for a change without looking at the flash
		looks        bool // the flash decides
		restore      bool // needs nothing
		clone        bool // with the token
		unknown      bool // with the token, where another chip is never restored
	}{
		"same chip":            {live, live, true, false, true, false, false},
		"same id, spelling":    {chip("T1", "4K", "0xaabb01"), live, true, false, true, false, false},
		"another chip":         {chip("T1", "4K", "AA:BB:02"), live, false, false, false, true, false},
		"no id in the backup":  {chip("T1", "4K", ""), live, false, true, false, true, true},
		"zero id":              {chip("T1", "4K", "00:00:00"), live, false, true, false, true, true},
		"both read all ones":   {chip("T1", "4K", "FF:FF:FF"), chip("T1", "4K", "ff:ff:ff"), false, true, false, true, true},
		"live chip without id": {live, chip("T1", "4K", ""), false, true, false, true, true},
		"another family":       {chip("T2", "4K", "AA:BB:01"), live, false, false, false, false, false},
		"another flash":        {chip("T1", "8K", "AA:BB:01"), live, false, false, false, false, false},
		"family not recorded":  {chip("", "4K", ""), live, false, true, false, true, true},
	} {
		m := &Meta{Chip: &c.backup}
		looked := false
		for _, same := range []bool{true, false} {
			err := m.ForChange("b", c.live, func() (bool, error) { looked = true; return same, nil })
			if want := c.change || c.looks && same; (err == nil) != want {
				t.Errorf("%s: change with equal flash %v: %v", name, same, err)
			}
		}
		if looked != c.looks {
			t.Errorf("%s: compared with the flash: %v", name, looked)
		}
		if clone, err := m.ForRestore("b", c.live, nil, true); (err == nil) != c.restore || clone {
			t.Errorf("%s: restore: clone %v, %v", name, clone, err)
		}
		for others, want := range map[bool]bool{true: c.clone, false: c.unknown} {
			if clone, err := m.ForRestore("b", c.live, yes, others); (err == nil) != (want || c.restore) || clone != want {
				t.Errorf("%s: restore with the token (others %v): clone %v, %v", name, others, clone, err)
			}
		}
		if m.Of(c.live) != c.restore {
			t.Errorf("%s: proven", name)
		}
	}
}
