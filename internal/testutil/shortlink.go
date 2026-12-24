package testutil

import (
	"bytes"
	"testing"
	"time"
)

// ShortLink is a serial link that takes at most Max bytes per write and never
// answers.
type ShortLink struct {
	Max int
	Got []byte
}

// Write implements io.Writer.
func (l *ShortLink) Write(b []byte) (int, error) {
	n := min(len(b), l.Max)
	l.Got = append(l.Got, b[:n]...)
	return n, nil
}

// Read implements io.Reader: a read timeout.
func (l *ShortLink) Read([]byte) (int, error) { time.Sleep(time.Millisecond); return 0, nil }

// SetReadTimeout implements the Link interfaces of the programmers.
func (l *ShortLink) SetReadTimeout(time.Duration) error { return nil }

// ResetInput implements the Link interfaces of the programmers.
func (l *ShortLink) ResetInput() error { return nil }

// ShortWrites checks that send puts the same bytes on a link that takes three
// at a time.
func ShortWrites(t *testing.T, send func(*ShortLink)) {
	t.Helper()
	whole, short := &ShortLink{Max: 1 << 20}, &ShortLink{Max: 3}
	send(whole)
	send(short)
	if len(whole.Got) < 4 || !bytes.Equal(whole.Got, short.Got) {
		t.Fatalf("sent % x\nwant % x", short.Got, whole.Got)
	}
}
