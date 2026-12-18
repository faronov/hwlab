// Command hwlab-plugin-jn516x is the NXP JN516x serial bootloader plugin.
package main

import (
	"github.com/faronov/hwlab/pkg/pluginsdk"
	jn516xplugin "github.com/faronov/hwlab/plugins/jn516x"
)

func main() { pluginsdk.Main(jn516xplugin.New()) }
