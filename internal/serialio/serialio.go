// Package serialio holds the small rules every serial instrument needs:
// commands are written completely, and a port path belongs to one device. It
// imports no serial driver, so cgo-free plugins can use it.
package serialio

import (
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"
)

// WriteAll writes the whole of p and returns how many bytes the port took in
// how many writes. A serial port may accept only part of a write (macOS USB
// CDC returned 1024 of a 1028-byte frame), so short writes continue with the
// rest; a write without progress fails. Success means that the driver took
// the bytes, not that the device acted on them.
func WriteAll(w io.Writer, p []byte) (n, writes int, err error) {
	for n < len(p) {
		m, werr := w.Write(p[n:])
		writes++
		if m < 0 || m > len(p)-n {
			return n, writes, fmt.Errorf("port reported %d bytes written of %d", m, len(p)-n)
		}
		n += m
		if werr != nil {
			return n, writes, werr
		}
		if m == 0 {
			return n, writes, io.ErrShortWrite
		}
	}
	return n, writes, nil
}

// SamePort reports whether two paths name one serial port of this host: the
// same path, a symlink to it (/dev/serial/by-id/...), the other half of a macOS
// cu./tty. pair, or another spelling of a Windows COM port.
func SamePort(a, b string) bool { return samePort(runtime.GOOS, a, b) }

func samePort(goos, a, b string) bool {
	return a != "" && b != "" && canonical(goos, a) == canonical(goos, b)
}

func canonical(goos, p string) string {
	if goos == "windows" {
		return strings.ToUpper(strings.TrimPrefix(p, `\\.\`))
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	p = filepath.Clean(p)
	if goos == "darwin" {
		if rest, ok := strings.CutPrefix(p, "/dev/tty."); ok {
			return "/dev/cu." + rest
		}
	}
	return p
}
