package pluginsdk

import (
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

// CheckIdentity compares InvokeRequest.expect_identity with what was just read
// from the connected chip. An empty expectation accepts every chip; an
// identity that could not be read matches none.
func CheckIdentity(expect string, live ...string) error {
	if expect == "" {
		return nil
	}
	var found []string
	for _, l := range live {
		if l == "" {
			continue
		}
		if pluginv1.NormalizeIdentity(l) == pluginv1.NormalizeIdentity(expect) {
			return nil
		}
		found = append(found, l)
	}
	what := "a chip whose identity cannot be read"
	if len(found) > 0 {
		what = "chip " + strings.Join(found, " / ")
	}
	return status.Errorf(codes.FailedPrecondition, "the device was selected by chip %s, seen there earlier, but %s is connected now: nothing was read or changed; list the devices and select by id", expect, what)
}
