// Package flashbackup is the store of full-flash backups shared by the
// programmers: what a backup is named after, how it is published and read, and
// into which chip it may be restored.
//
// A backup is <name>.bin (main flash), one file per separately stored region
// (<name>.bin.ccfg, ...) and <name>.bin.json. The name contains the chip's
// identity and a digest over the identity and every region, so two different
// states never share a name. The manifest is published last: a backup without
// one is not a backup. Nothing is ever overwritten.
package flashbackup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/ownedtemp"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// Chip is the identity of the silicon a backup was read from.
type Chip struct {
	// Kind is the MCU family or part and Geometry its flash: a backup only
	// ever fits a chip that has both. An empty Kind is not known.
	Kind     string `json:"kind"`
	Geometry string `json:"geometry"`
	// UID identifies this one chip: a unique id or a factory address, in any
	// spelling. Empty when the target offers none.
	UID string `json:"uid,omitempty"`
	// Source is where UID was read, or why there is none.
	Source string `json:"uid_source"`
}

// id is the one spelling of UID. A blank register (all 0 or all F) is no id:
// every chip that has none reads the same.
func (c Chip) id() string {
	s := strings.TrimPrefix(pluginv1.NormalizeIdentity(c.UID), "0x")
	if strings.Trim(s, "0") == "" || strings.Trim(s, "f") == "" {
		return ""
	}
	return s
}

// STM32 is the chip of a backup of the user flash of an STM32. ST-Link and USB
// DFU read the same bytes and accept each other's backups. secureBase is the
// start of the CPU2 area of an STM32WB, which FUS operations move.
func STM32(devID uint16, userBytes int, secureBase string) Chip {
	c := Chip{Kind: fmt.Sprintf("STM32 dev 0x%03x", devID), Geometry: fmt.Sprintf("%d bytes of user flash", userBytes), Source: "an earlier version did not record it"}
	if secureBase != "" {
		c.Geometry += ", secure start " + secureBase
	}
	return c
}

// Region is one separately stored part of a backup, read twice.
type Region struct {
	Name string
	// Suffix is appended to the .bin name; empty for the main flash.
	Suffix string
	Data   []byte
	// SecondRead is the SHA-256 of the second read, which must agree.
	SecondRead string
}

// Set is a backup ready to be published. The first region is the main flash.
type Set struct {
	Prefix  string
	Chip    Chip
	Regions []Region
}

type region struct {
	Name       string `json:"name"`
	File       string `json:"file"`
	SizeBytes  int    `json:"size_bytes"`
	SHA256     string `json:"sha256"`
	SecondRead string `json:"second_read_sha256"`
}

// Meta is what this package adds to a plugin's manifest. A backup of an
// earlier version has none; the plugin then fills Chip from its own fields.
type Meta struct {
	Chip    *Chip    `json:"identity,omitempty"`
	Regions []region `json:"regions,omitempty"`
	Key     string   `json:"key,omitempty"`
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func (s Set) meta() Meta {
	c := s.Chip
	c.UID = c.id()
	m := Meta{Chip: &c}
	for _, r := range s.Regions {
		m.Regions = append(m.Regions, region{Name: r.Name, SizeBytes: len(r.Data), SHA256: sum(r.Data), SecondRead: r.SecondRead})
	}
	m.Key = m.key()
	for i, r := range s.Regions {
		m.Regions[i].File = s.name(m) + r.Suffix
	}
	return m
}

// key digests what makes two backups different: chip and contents.
func (m Meta) key() string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%q %q %q\n", m.Chip.Kind, m.Chip.UID, m.Chip.Geometry)
	for _, r := range m.Regions {
		_, _ = fmt.Fprintf(h, "%q %d %s\n", r.Name, r.SizeBytes, r.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s Set) name(m Meta) string {
	id := m.Chip.UID
	if id == "" {
		id = "nouid"
	}
	return fmt.Sprintf("%s-%s-%s-%s.bin", s.Prefix, id, m.Regions[0].SHA256[:12], m.Key[:12])
}

// Name is the file name of the main flash.
func (s Set) Name() string { return s.name(s.meta()) }

// Publish stores the set in dir with the plugin's manifest (a pointer to its
// structure) extended by Meta, reads it back with Load and leaves in manifest
// what is on disk. The same state of the same chip is stored once: reused then
// is true and nothing is written.
func (s Set) Publish(dir string, manifest any) (path string, reused bool, err error) {
	return s.publish(dir, "", manifest)
}

// PublishAs is Publish under a file name chosen by the caller.
func (s Set) PublishAs(path string, manifest any) error {
	_, _, err := s.publish(filepath.Dir(path), filepath.Base(path), manifest)
	return err
}

func (s Set) publish(dir, name string, manifest any) (path string, reused bool, err error) {
	defer func() {
		if err != nil {
			err = status.Errorf(codes.FailedPrecondition, "no backup was stored: %v", err)
		}
	}()
	if len(s.Regions) == 0 || len(s.Regions[0].Data) == 0 {
		return "", false, errors.New("nothing to back up")
	}
	m := s.meta()
	if name != "" {
		for i, r := range s.Regions {
			m.Regions[i].File = name + r.Suffix
		}
	}
	for _, r := range m.Regions {
		if r.SHA256 != r.SecondRead {
			return "", false, fmt.Errorf("%s: the two reads differ (%s vs %s)", r.Name, r.SHA256, r.SecondRead)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	path = filepath.Join(dir, m.Regions[0].File)
	if _, err := os.Stat(path + ".json"); err == nil {
		reused = true
	} else {
		doc, err := merge(manifest, m)
		if err != nil {
			return "", false, err
		}
		// The data is on the disk before the manifest vouches for it.
		for i, r := range m.Regions {
			if err := put(filepath.Join(dir, r.File), s.Regions[i].Data); err != nil {
				return "", false, err
			}
		}
		if err := errors.Join(syncDir(dir), put(path+".json", doc), syncDir(dir)); err != nil {
			return "", false, err
		}
	}
	if _, got, err := Load(path, manifest); err != nil {
		return "", false, err
	} else if got.Key != m.Key {
		return "", false, fmt.Errorf("%s holds another backup and is not overwritten", path)
	}
	return path, reused, nil
}

// put publishes one file durably, or accepts the identical one that is there.
func put(path string, b []byte) error {
	err := ownedtemp.Publish(path, false, func(w io.Writer) error {
		if _, err := w.Write(b); err != nil {
			return err
		}
		return w.(*os.File).Sync()
	})
	if errors.Is(err, fs.ErrExist) {
		if old, rerr := os.ReadFile(path); rerr == nil && bytes.Equal(old, b) {
			return nil
		}
		return fmt.Errorf("%s exists with different content and is not overwritten", path)
	}
	return err
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" { // directories cannot be flushed there
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func merge(manifest any, m Meta) ([]byte, error) {
	doc := map[string]any{}
	for _, v := range []any{manifest, m, map[string]any{"file": m.Regions[0].File, "created_utc": time.Now().UTC().Format(time.RFC3339)}} {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			return nil, err
		}
	}
	b, err := json.MarshalIndent(doc, "", "  ")
	return append(b, '\n'), err
}

// Load reads a backup, checks every file against the manifest and decodes the
// manifest into the plugin's own structure. A backup of an earlier version has
// none of the fields of Meta; one that has only some of them is damaged.
func Load(path string, manifest any) (map[string][]byte, *Meta, error) {
	main, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	mb, err := os.ReadFile(path + ".json")
	if err != nil {
		return nil, nil, fmt.Errorf("no manifest %s.json: only backups written by FlashProgramming.backup are accepted", path)
	}
	var head struct {
		SizeBytes  int    `json:"size_bytes"`
		SHA256     string `json:"sha256"`
		SecondRead string `json:"second_read_sha256"`
	}
	m := &Meta{}
	for _, v := range []any{manifest, &head, m} {
		if err := json.Unmarshal(mb, v); err != nil {
			return nil, nil, fmt.Errorf("manifest: %w", err)
		}
	}
	if sum(main) != head.SHA256 || head.SizeBytes != 0 && len(main) != head.SizeBytes {
		return nil, nil, fmt.Errorf("backup %s does not match the SHA-256 or size in its manifest: refusing to use it", path)
	}
	if head.SHA256 != head.SecondRead {
		return nil, nil, errors.New("the manifest does not record two identical reads")
	}
	if m.Chip == nil && len(m.Regions) == 0 && m.Key == "" {
		return map[string][]byte{"": main}, m, nil
	}
	if m.Chip == nil || len(m.Regions) == 0 || m.key() != m.Key {
		return nil, nil, fmt.Errorf("the manifest %s.json is damaged: refusing to use it", path)
	}
	out := map[string][]byte{"": main}
	for i, r := range m.Regions {
		b := main
		if i > 0 {
			if filepath.Base(r.File) != r.File {
				return nil, nil, fmt.Errorf("manifest: %q is not a plain file name", r.File)
			}
			if b, err = os.ReadFile(filepath.Join(filepath.Dir(path), r.File)); err != nil {
				return nil, nil, fmt.Errorf("%s of the backup: %w", r.Name, err)
			}
		}
		if len(b) != r.SizeBytes || sum(b) != r.SHA256 || r.SHA256 != r.SecondRead {
			return nil, nil, fmt.Errorf("%s of backup %s does not match its manifest: refusing to use it", r.Name, path)
		}
		out[r.Name] = b
	}
	return out, m, nil
}

// Named loads the backup a call names in args[key] with the plugin's load.
func Named[M any](args map[string]any, key string, load func(path string) ([]byte, M, error)) (path string, b []byte, m M, err error) {
	path, _ = args[key].(string)
	if path == "" {
		return "", nil, m, status.Errorf(codes.PermissionDenied, "refusing to modify flash without a verified full backup of this chip: take one with FlashProgramming.backup and pass %s=<path of the .bin>", key)
	}
	if b, m, err = load(path); err != nil {
		err = status.Errorf(codes.FailedPrecondition, "backup %s: %v", path, err)
	}
	return path, b, m, err
}

// CloneToken confirms writing a backup into a chip it is not proven to be of.
const CloneToken = "clone-addresses-and-keys"

// CloneProps is the argument of such a restore.
const CloneProps = `"confirm_clone":{"type":"string","enum":["` + CloneToken + `"],"description":"DANGEROUS: restore a backup that is not proven to be of this chip. Unless it is this chip's own, the chip then carries another one's addresses, keys and counters. hwlab first takes a backup of the connected chip"}`

// compare is the only comparison of a backup with the connected chip. why
// says what is wrong; fits is false when family or flash differ, which nothing
// can override; known is false when one of the two has no id.
func (m *Meta) compare(live Chip) (fits, known bool, why string) {
	c := m.Chip
	switch {
	case c.Kind != "" && c.Kind != live.Kind || c.Geometry != live.Geometry:
		return false, true, fmt.Sprintf("it is of another chip type or flash (%s, %s) than the connected one (%s, %s)", c.Kind, c.Geometry, live.Kind, live.Geometry)
	case c.id() == "":
		return true, false, "it does not say which chip it is of (" + c.Source + ")"
	case live.id() == "":
		return true, false, "the connected chip has no unique id (" + live.Source + ")"
	case c.id() != live.id():
		return true, true, fmt.Sprintf("it is of another chip (%s) than the connected one (%s)", c.id(), live.id())
	}
	return true, true, ""
}

// Fits refuses a backup of another MCU family or flash; it needs no live id.
func (m *Meta) Fits(path string, live Chip) error {
	if fits, _, why := m.compare(live); !fits {
		return status.Errorf(codes.FailedPrecondition, "backup %s: %s", path, why)
	}
	return nil
}

// Of reports a backup that is proven to be of the connected chip.
func (m *Meta) Of(live Chip) bool { _, _, why := m.compare(live); return why == "" }

// ForChange decides whether the backup serves as the way back of an erase or a
// program. Where nobody can tell which chip it is of, holds must confirm that
// it equals the flash; a caller that compares them anyway passes nil.
func (m *Meta) ForChange(path string, live Chip, holds func() (bool, error)) error {
	_, known, why := m.compare(live)
	if known && why != "" {
		return status.Errorf(codes.FailedPrecondition, "backup %s: %s: take a backup of the connected chip", path, why)
	}
	if known || holds == nil {
		return nil
	}
	if same, err := holds(); err != nil {
		return err
	} else if !same {
		return status.Errorf(codes.FailedPrecondition, "backup %s: %s, and it differs from the flash: take a new one", path, why)
	}
	return nil
}

// ForRestore decides whether the backup may be written into the connected
// chip. A backup of this very chip needs nothing. Any other needs the token
// and clone is true: the caller then takes a Receiver before the first write.
// others is false for a plugin that never restores the backup of a chip that
// is known to be another one. args are those of the call itself.
func (m *Meta) ForRestore(path string, live Chip, args map[string]any, others bool) (clone bool, err error) {
	fits, known, why := m.compare(live)
	switch {
	case why == "":
		return false, nil
	case !fits || known && !others:
		return false, status.Errorf(codes.FailedPrecondition, "refusing to restore backup %s: %s", path, why)
	case args["confirm_clone"] != CloneToken:
		return false, status.Errorf(codes.FailedPrecondition, "refusing to restore backup %s: %s. Unless it is this chip's own, addresses, network keys and counters are cloned. If that is meant, pass confirm_clone=%q: hwlab then takes a backup of the connected chip before it writes", path, why, CloneToken)
	}
	return true, nil
}

// Receiver is the backup of the connected chip that hwlab takes itself right
// before the first write of a clone. A nil Receiver is an ordinary restore.
type Receiver struct {
	Path string
	// Note says why there is no backup.
	Note string
}

// Receive takes it with the plugin's own backup function, for a clone only.
func Receive(clone bool, take func() (map[string]any, error)) (*Receiver, error) {
	if !clone {
		return nil, nil
	}
	r, err := take()
	if err != nil {
		return nil, fmt.Errorf("the connected chip could not be backed up, so nothing was written: %w", err)
	}
	path, _ := r["path"].(string)
	return &Receiver{Path: path}, nil
}

// Report adds the clone to the result of the restore.
func (r *Receiver) Report(res map[string]any) {
	if r == nil {
		return
	}
	res["cloned"] = true
	res["clone_warning"] = "unless the backup was this chip's own, this chip is now a copy of another one: its addresses, network keys and counters are cloned; never run both on one network"
	res["receiver_backup"] = r.Path
	if r.Note != "" {
		res["receiver_note"] = r.Note
	}
}

// Wrap names the backup in every error after it was taken.
func (r *Receiver) Wrap(err error) error {
	if r == nil || err == nil {
		return err
	}
	if r.Path == "" {
		return fmt.Errorf("%w. There is no backup of what the chip held before: %s", err, r.Note)
	}
	return fmt.Errorf("%w. What the chip held before is in %s", err, r.Path)
}
