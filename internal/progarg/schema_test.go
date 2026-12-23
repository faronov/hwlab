package progarg_test

import (
	"encoding/json"
	"testing"

	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
	bflb "github.com/faronov/hwlab/plugins/bflb"
	ccdebugger "github.com/faronov/hwlab/plugins/ccdebugger"
	cmsisdap "github.com/faronov/hwlab/plugins/cmsisdap"
	esprom "github.com/faronov/hwlab/plugins/esprom"
	espusbjtag "github.com/faronov/hwlab/plugins/espusbjtag"
	jlink "github.com/faronov/hwlab/plugins/jlink"
	jn516x "github.com/faronov/hwlab/plugins/jn516x"
	stlink "github.com/faronov/hwlab/plugins/stlink"
	stm32dfu "github.com/faronov/hwlab/plugins/stm32dfu"
	telink "github.com/faronov/hwlab/plugins/telink"
	tibsl "github.com/faronov/hwlab/plugins/tibsl"
	xds110 "github.com/faronov/hwlab/plugins/xds110"
)

// Every programmer declares both names of the load address where an image is
// loaded, and base nowhere else: the core refuses an undeclared one.
func TestEveryProgrammerDeclaresTheLoadAddress(t *testing.T) {
	for _, p := range []interface{ Info() *pluginv1.PluginInfo }{
		bflb.New(), ccdebugger.New(), cmsisdap.New(), esprom.New(), espusbjtag.New(), jlink.New(), jn516x.New(), stlink.New(),
		stm32dfu.New(), telink.New(), tibsl.New(), xds110.New(),
	} {
		info := p.Info()
		found := 0
		for _, m := range info.GetMethods() {
			if m.GetCapability() != pluginv1.CapFlashProgramming {
				continue
			}
			var s struct {
				Properties map[string]json.RawMessage `json:"properties"`
			}
			if err := json.Unmarshal([]byte(m.GetArgsSchemaJson()), &s); err != nil {
				t.Errorf("%s %s: %v", info.GetId(), m.GetName(), err)
				continue
			}
			_, addr := s.Properties["address"]
			_, base := s.Properties["base"]
			loads := m.GetName() == "program" || m.GetName() == "verify"
			if loads {
				found++
			}
			if base != loads || loads && !addr {
				t.Errorf("%s FlashProgramming.%s: address declared %v, base declared %v", info.GetId(), m.GetName(), addr, base)
			}
		}
		if found == 0 {
			t.Errorf("%s: no program or verify method", info.GetId())
		}
	}
}
