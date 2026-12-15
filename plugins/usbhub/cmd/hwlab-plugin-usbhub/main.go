// hwlab-plugin-usbhub switches USB hub ports (per-port power) through uhubctl.
package main

import (
	"github.com/faronov/hwlab/pkg/pluginsdk"
	usbhubplugin "github.com/faronov/hwlab/plugins/usbhub"
)

func main() { pluginsdk.Main(usbhubplugin.New()) }
