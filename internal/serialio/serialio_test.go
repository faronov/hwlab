package serialio

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// chunky accepts at most max bytes per write; 0 makes no progress.
type chunky struct {
	bytes.Buffer
	max int
}

func (c *chunky) Write(p []byte) (int, error) { return c.Buffer.Write(p[:min(len(p), c.max)]) }

func TestWriteAllContinuesShortWrites(t *testing.T) {
	c := &chunky{max: 2}
	if n, writes, err := WriteAll(c, []byte("hello")); n != 5 || writes != 3 || err != nil || c.String() != "hello" {
		t.Fatalf("n=%d writes=%d err=%v got %q", n, writes, err, c.String())
	}
	if n, _, err := WriteAll(&chunky{}, []byte("x")); n != 0 || !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("a write without progress must fail: n=%d err=%v", n, err)
	}
}

func TestSamePort(t *testing.T) {
	dir := t.TempDir()
	port, link := filepath.Join(dir, "ttyACM0"), filepath.Join(dir, "by-id")
	if err := os.WriteFile(port, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(port, link); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		os, a, b string
		want     bool
	}{
		{"linux", port, port, true}, {"linux", link, port, true}, {"linux", "/dev/ttyACM0", "/dev/ttyACM1", false}, {"linux", "", "", false},
		{"darwin", "/dev/tty.usbmodem1", "/dev/cu.usbmodem1", true}, {"linux", "/dev/tty.usbmodem1", "/dev/cu.usbmodem1", false},
		{"windows", `\\.\COM12`, "COM12", true}, {"windows", "com3", "COM3", true}, {"windows", "COM1", "COM12", false},
	} {
		if got := samePort(c.os, c.a, c.b); got != c.want {
			t.Errorf("%s: samePort(%q, %q) = %v", c.os, c.a, c.b, got)
		}
	}
}
