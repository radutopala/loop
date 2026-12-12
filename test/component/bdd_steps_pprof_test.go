//go:build component

package component

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/cucumber/godog"
)

// pprofSyncWait is how long the daemon may take to pick up a pprof config
// change: it re-reads the config every 5s.
const pprofSyncWait = 15 * time.Second

// setGlobalPprofConfig saves the global config through the API with its
// pprof block set to settings, replacing the block an earlier call added.
func (tc *TestContext) setGlobalPprofConfig(settings *godog.DocString) error {
	return tc.setGlobalConfigBlock("pprof", settings.Content)
}

// removeGlobalPprofConfig drops the block setGlobalPprofConfig added, so
// later scenarios see the global config without it.
func (tc *TestContext) removeGlobalPprofConfig() error {
	return tc.removeGlobalConfigBlock("pprof")
}

// setGlobalConfigBlock saves the global config through the API with its
// key block set to settings, first in the object, replacing the block an
// earlier call added.
func (tc *TestContext) setGlobalConfigBlock(key, settings string) error {
	_, raw, err := tc.globalConfigFile()
	if err != nil {
		return err
	}
	raw = withoutConfigBlock(raw, key)
	open := strings.Index(raw, "{")
	if open < 0 {
		return fmt.Errorf("global config isn't an object: %q", raw)
	}
	start, end := configBlockMarks(key)
	return tc.saveGlobalConfig(raw[:open+1] + "\n" + start + "\n\"" + key + "\": " + strings.TrimSpace(settings) + ",\n" + end + "\n" + raw[open+1:])
}

// removeGlobalConfigBlock drops the key block setGlobalConfigBlock added.
func (tc *TestContext) removeGlobalConfigBlock(key string) error {
	_, raw, err := tc.globalConfigFile()
	if err != nil {
		return err
	}
	return tc.saveGlobalConfig(withoutConfigBlock(raw, key))
}

// configBlockMarks are the comments around the key block
// setGlobalConfigBlock adds.
func configBlockMarks(key string) (string, string) {
	return "// bdd " + key + " start", "// bdd " + key + " end"
}

// withoutConfigBlock returns raw without the key block setGlobalConfigBlock
// added.
func withoutConfigBlock(raw, key string) string {
	startMark, endMark := configBlockMarks(key)
	if start, end := strings.Index(raw, startMark), strings.Index(raw, endMark); start >= 0 && end > start {
		return raw[:start] + raw[end+len(endMark)+1:]
	}
	return raw
}

// waitForPprofServing waits until the daemon serves the pprof index on addr.
func (tc *TestContext) waitForPprofServing(addr string) error {
	client := &http.Client{Timeout: 2 * time.Second}
	var last string
	for deadline := time.Now().Add(pprofSyncWait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		resp, err := client.Get("http://" + addr + "/debug/pprof/")
		if err != nil {
			last = err.Error()
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
		last = resp.Status
	}
	return fmt.Errorf("pprof not served on %s: %s", addr, last)
}

// waitForPprofClosed waits until nothing listens on addr.
func (tc *TestContext) waitForPprofClosed(addr string) error {
	for deadline := time.Now().Add(pprofSyncWait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return nil
		}
		conn.Close()
	}
	return fmt.Errorf("%s still accepts connections", addr)
}
