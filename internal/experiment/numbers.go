package experiment

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/faronov/hwlab/internal/progarg"
)

// checkNumbers refuses numbers YAML reads differently than a person or a
// plugin does, while their text is still there: "0100000" is octal 32768 to
// YAML, "1_024" is 1024 and "008" is 8. Addresses and sizes must be written as
// progarg.ParseUint reads them; any other integer may just not start with an
// ambiguous zero.
func checkNumbers(n *yaml.Node, key string) error {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if err := checkNumbers(n.Content[i+1], n.Content[i].Value); err != nil {
				return err
			}
		}
		return nil
	case yaml.ScalarNode:
		return checkScalar(n, key)
	case yaml.AliasNode: // only a scalar gets a new meaning from its key
		if n.Alias.Kind == yaml.ScalarNode {
			return checkScalar(n.Alias, key)
		}
		return nil
	}
	for _, c := range n.Content {
		if err := checkNumbers(c, key); err != nil {
			return err
		}
	}
	return nil
}

func checkScalar(n *yaml.Node, key string) error {
	tag := n.ShortTag()
	if tag != "!!int" && tag != "!!float" {
		return nil
	}
	fail := func(err error) error {
		return fmt.Errorf("line %d: %s: %s: %w; quote it when it is text", n.Line, key, n.Value, err)
	}
	if progarg.AddressKeys[key] && (tag == "!!int" || !fractional(n.Value)) {
		if _, err := progarg.ParseUint(n.Value); err != nil {
			return fail(err)
		}
		return nil
	}
	if progarg.AmbiguousZero(n.Value) {
		return fail(progarg.ErrLeadingZero)
	}
	return nil
}

// fractional: an oscilloscope offset of 0.2 or -1e-3 shares its name with a
// flash offset; the core refuses it where it is an address.
func fractional(s string) bool { return strings.ContainsAny(s, ".eE") }
