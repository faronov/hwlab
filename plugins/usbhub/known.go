package usbhubplugin

import (
	"fmt"
	"strings"

	"github.com/faronov/hwlab/plugins/usbhub/uhubctl"
)

// notCut lists hubs that declare per-port power switching and report a port as
// off, but were seen to keep 5 V on it. The id is that of the hub chip: another
// board with it can have the power switches that this one lacks, but until
// somebody has measured that, it is not trusted.
var notCut = map[string]string{
	"0bda:5411": "Realtek, USB 2 half: both halves off for 20 s, the RAM of the target survived",
	"0bda:0411": "Realtek, USB 3 half of 0bda:5411: both halves off for 20 s, the RAM of the target survived",
}

const argReenumerateOnly = "reenumerate_only"

// Values of rail_state and of the plan's power_cut.
const (
	railUnverified = "unverified"
	railKept       = "known_not_cut"
)

// powerCut says what is known about the 5 V of a port of these hubs (a hub and
// its USB 3 companion) while the port is off.
func powerCut(hubs []uhubctl.Hub) (state, note string) {
	for _, h := range hubs {
		if seen, ok := notCut[strings.ToLower(h.VIDPID)]; ok {
			return railKept, fmt.Sprintf("this hub (%s) reports the port off but is known to keep 5 V on (%s): the device loses its USB connection, not its power, and is not reset", h.VIDPID, seen)
		}
	}
	return railUnverified, "a real power cut was not verified: " + railNote
}
