package cli

import "testing"

func TestScalarsWithALeadingZeroStayText(t *testing.T) {
	for in, want := range map[string]any{"0100000": "0100000", "0o17": "0o17", "00123": "00123", "0x100": 256.0, "0": 0.0, "10": 10.0, "0.5": 0.5, "true": true} {
		if got := parseScalar(in); got != want {
			t.Errorf("%q -> %v (%T), want %v", in, got, got, want)
		}
	}
}
