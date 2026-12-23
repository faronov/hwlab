package experiment

import (
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/faronov/hwlab/internal/progarg"
)

// checkNumbers refuses an unquoted integer with a leading zero anywhere in a
// document: YAML reads "address: 0100000" as octal 32768, a person reads
// 100000. The original spelling is gone once the document is decoded.
func checkNumbers(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0 &&
		n.ShortTag() == "!!int" && progarg.AmbiguousZero(n.Value) {
		return fmt.Errorf("line %d: %s: %w; quote it when it is text", n.Line, n.Value, progarg.ErrLeadingZero)
	}
	for _, c := range n.Content {
		if err := checkNumbers(c); err != nil {
			return err
		}
	}
	return nil
}
