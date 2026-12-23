package app

import (
	"context"
	"fmt"
	"sort"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/device"
	"github.com/faronov/hwlab/internal/plugin"
	"github.com/faronov/hwlab/internal/policy"
)

const prepareConfigTimeout = 15 * time.Second

// prepareConfig asks the plugin what cfg really does (defaults, aliases and
// values included), authorises every dangerous effect and returns the
// effective configuration, which is the one to open the device with. Nothing
// has touched the device when it fails.
func (a *App) prepareConfig(ctx context.Context, b plugin.Backend, d device.Device, cfg map[string]any, confirmed bool) (map[string]any, error) {
	dangers := map[string]bool{}
	declared := b.Info().GetDangerousConfigKeys()
	for _, k := range declared {
		if _, ok := cfg[k]; ok {
			dangers[k] = true
		}
	}
	var effects []string
	pctx, cancel := context.WithTimeout(ctx, prepareConfigTimeout)
	defer cancel()
	pc, err := b.PrepareConfig(pctx, d.LocalID, cfg)
	switch {
	case status.Code(err) == codes.Unimplemented:
		if len(declared) > 0 && len(cfg) > 0 {
			for k := range cfg {
				dangers[k] = true
			}
			effects = []string{"this build of the plugin cannot tell what the configuration does (rebuild it with this version of hwlab)"}
		}
	case err != nil:
		return nil, fmt.Errorf("configuration of %s: %w", d.ID, err)
	default:
		cfg = pc.GetConfig().AsMap()
		for _, dg := range pc.GetDangers() {
			dangers[dg.GetKey()] = true
			if s := dg.GetDescription(); s != "" {
				effects = append(effects, s)
			}
		}
	}
	if len(dangers) == 0 {
		return cfg, nil
	}
	keys := make([]string, 0, len(dangers))
	for k := range dangers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	act := policy.Action{Kind: policy.KindConfig, Plugin: d.PluginID, Device: d.LocalID, ConfigKeys: keys, Effects: effects}
	return cfg, a.Policy.Authorize(act, confirmed)
}
