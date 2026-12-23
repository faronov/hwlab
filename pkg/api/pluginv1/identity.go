package pluginv1

import "strings"

// NormalizeIdentity reduces the spellings of a chip identity (MAC, IEEE
// address) to one: lower case without separators.
func NormalizeIdentity(s string) string {
	return strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "", " ", "").Replace(s))
}
