//go:build !jn516x_readonly

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/faronov/hwlab/plugins/jn516x/jnbl"
	"github.com/faronov/hwlab/plugins/jn516x/jntool"
)

// readOnly is set in the read-only build (tag jn516x_readonly), which has no
// restore or flash compiled in.
const readOnly = false

func restore(s *jntool.Session, bk *jntool.Backup, confirm string, noEEP bool, stdout io.Writer) error {
	if err := s.Restore(bk, jntool.RestoreOptions{Confirm: confirm, NoEEPROM: noEEP}); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "restored %s onto the %s (factory MAC %s): flash%s read back equal\n", bk.Path, s.Chip.Name, bk.M.FactoryMAC,
		map[bool]string{true: " and EEPROM", false: ""}[bk.EEPROM != nil && !noEEP])
	return nil
}

type flashFlags struct {
	backup, board      string
	sha256             string
	retry              bool
	noBackup, anyImage bool
	noProbe            bool
}

type flashPlan struct {
	image  []byte
	path   string
	backup *jntool.Backup
	opts   jntool.FlashOptions
}

// plan checks everything that needs no chip: the image, the backup, the
// board and the image's RF settings for it.
func (f *flashFlags) plan(image string, sim bool) (*flashPlan, error) {
	if (f.backup == "") == !f.noBackup {
		return nil, &exitErr{2, errors.New("flash needs --backup DIR (this chip's backup) or --no-backup")}
	}
	if f.sha256 == "" {
		return nil, &exitErr{2, errors.New("flash needs --sha256 HEX: the image's SHA-256 from the guide's line for your board")}
	}
	b, err := os.ReadFile(image)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	if got := hex.EncodeToString(sum[:]); got != strings.ToLower(strings.TrimSpace(f.sha256)) {
		return nil, fmt.Errorf("%s has SHA-256 %s, not %s: copy it again; nothing was done", image, got, f.sha256)
	}
	if im, err := jnbl.ParseImage(b, false); err != nil {
		return nil, err
	} else if err := jnbl.CheckApplication(im.Data); err != nil {
		return nil, fmt.Errorf("%s: %w; nothing was done", image, err)
	}
	if f.retry && f.noBackup {
		return nil, &exitErr{2, errors.New("--retry checks the backup: use it with --backup DIR")}
	}
	p := &flashPlan{image: b, path: image, opts: jntool.FlashOptions{NoBackup: f.noBackup, SHA256: f.sha256, Retry: f.retry}}
	if !f.noBackup {
		if p.backup, err = jntool.LoadBackup(f.backup); err != nil {
			return nil, fmt.Errorf("backup: %w", err)
		}
		p.opts.Backup = p.backup
	}
	switch {
	case f.anyImage:
		p.opts.SkipBoardCheck = true
	case f.board == "auto" && sim:
		p.opts.SkipBoardCheck = true
	case f.board == "auto":
		if p.opts.Board, err = jntool.DetectBoard(); err != nil {
			return nil, fmt.Errorf("%w: name it with --board, or --any-image", err)
		}
	default:
		p.opts.Board = f.board
	}
	if !p.opts.SkipBoardCheck {
		if err := jntool.CheckBoardImage(p.opts.Board, b); err != nil {
			return nil, fmt.Errorf("%w; nothing was done (--any-image skips this check)", err)
		}
	}
	return p, nil
}

func flash(s *jntool.Session, p *flashPlan, stdout io.Writer) error {
	r, err := s.Flash(p.image, p.opts)
	if err != nil {
		return err
	}
	v := r.Variant
	if v == "" {
		v = "no RF module variant"
	}
	_, _ = fmt.Fprintf(stdout, "flashed %s (%s) onto the %s; EEPROM erased", p.path, v, s.Chip.Name)
	if r.Verified {
		_, _ = fmt.Fprint(stdout, "; image read back equal")
	} else {
		_, _ = fmt.Fprint(stdout, "; NOT read back (read protected)")
	}
	_, _ = fmt.Fprintln(stdout)
	if r.EEPROMChanged {
		_, _ = fmt.Fprintln(stdout, "note: the EEPROM had changed since the backup (the network ran on): a restore brings back the backup's state")
	}
	return nil
}

// probe asks the new firmware for its version at 115200 Bd.
func probe(port string, stdout io.Writer) error {
	conn, err := openSerial(port)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetBaud(115200); err != nil {
		return err
	}
	v, err := jntool.ProbeFirmware(conn.Link)
	if err != nil {
		return fmt.Errorf("%w: the image may not start; run flash again or restore the backup", err)
	}
	_, _ = fmt.Fprintf(stdout, "the new firmware answers: version %s\n", v)
	return nil
}
