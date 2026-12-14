//go:build component

package component

import (
	"fmt"

	"github.com/tailscale/hujson"
)

// clearSendMode drops desktop.send_mode from the global config, so the
// composer starts from Queue. Scenarios share the daemon, and with it the
// mode an earlier one picked.
func (tc *TestContext) clearSendMode() error {
	_, raw, err := tc.globalConfigFile()
	if err != nil {
		return err
	}
	v, err := hujson.Parse([]byte(raw))
	if err != nil {
		return fmt.Errorf("parsing global config: %w", err)
	}
	if v.Find("/desktop/send_mode") == nil {
		return nil
	}
	if err := v.Patch([]byte(`[{"op":"remove","path":"/desktop/send_mode"}]`)); err != nil {
		return fmt.Errorf("removing desktop.send_mode: %w", err)
	}
	return tc.saveGlobalConfig(v.String())
}
