package app

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/faronov/hwlab/internal/device"
	"github.com/faronov/hwlab/internal/plugin"
	"github.com/faronov/hwlab/internal/policy"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

const prepareConfigTimeout = 15 * time.Second

// prepareConfig asks the plugin what cfg really does (defaults, aliases and
// values included), authorises every dangerous effect and returns the
// effective configuration, which is the one to open the device with, and
// whether it is dangerous. Nothing has touched the device when it fails.
func (a *App) prepareConfig(ctx context.Context, b plugin.Backend, d device.Device, cfg map[string]any, use pluginv1.ConfigUse, confirmed bool) (effective map[string]any, dangerous bool, err error) {
	dangers := map[string]bool{}
	for _, k := range b.Info().GetDangerousConfigKeys() {
		if _, ok := cfg[k]; ok {
			dangers[k] = true
		}
	}
	var effects []string
	pctx, cancel := context.WithTimeout(ctx, prepareConfigTimeout)
	defer cancel()
	pc, err := b.PrepareConfig(pctx, d.LocalID, cfg, use)
	if err != nil {
		return nil, false, fmt.Errorf("configuration of %s: %w", d.ID, err)
	}
	cfg = pc.GetConfig().AsMap()
	for _, dg := range pc.GetDangers() {
		dangers[dg.GetKey()] = true
		if s := dg.GetDescription(); s != "" {
			effects = append(effects, s)
		}
	}
	if len(dangers) == 0 {
		return cfg, false, nil
	}
	keys := make([]string, 0, len(dangers))
	for k := range dangers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	act := policy.Action{Kind: policy.KindConfig, Plugin: d.PluginID, Device: d.LocalID, ConfigKeys: keys, Effects: effects}
	return cfg, true, a.Policy.Authorize(act, confirmed)
}
