// Command hwlab-plugin-lpm01a serves the X-NUCLEO-LPM01A plugin over the hwlab
// plugin protocol. It is launched by hwlab; running it by hand just waits for a
// core.
package main

import (
	"github.com/faronov/hwlab/pkg/pluginsdk"
	"github.com/faronov/hwlab/plugins/lpm01a"
)

func main() { pluginsdk.Main(lpm01a.New()) }
