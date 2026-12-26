// Command hwlab-plugin-psp serves the GW Instek PSP power supply plugin over
// the hwlab plugin protocol.
package main

import (
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/psp"
)

func main() { pluginsdk.Main(psp.New()) }
