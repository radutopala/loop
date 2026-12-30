package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// ErrNoNetTrace reports that no network trace is being recorded.
var ErrNoNetTrace = errors.New("no NetLog is being recorded: start one first")

// netTrace collects a running NetLog recording.
type netTrace struct {
	events   []json.RawMessage
	stopping bool
	complete chan struct{}
}

// StartNetTrace starts recording Chrome's NetLog: what its network stack
// does, browser-initiated requests included.
//
// It goes through the Tracing domain, as Chrome's own export needs a save
// dialog, which headless Chrome doesn't have, or a flag at launch. So the
// events are in Chrome's trace format, and Chrome leaves cookie values out.
func (d *DevTools) StartNetTrace(ctx context.Context) error {
	d.mu.Lock()
	if d.trace != nil {
		d.mu.Unlock()
		return errors.New("a NetLog is already being recorded: stop it first")
	}
	d.trace = &netTrace{events: []json.RawMessage{}, complete: make(chan struct{})}
	d.mu.Unlock()
	err := d.call(ctx, "", "Tracing.start", map[string]any{
		"transferMode": "ReportEvents",
		"traceConfig": map[string]any{
			// A full buffer drops the oldest events, not the newest.
			"recordMode":         "recordContinuously",
			"includedCategories": []string{"netlog"},
			"excludedCategories": []string{"*"},
		},
	}, nil)
	if err != nil {
		d.dropTrace()
	}
	return err
}

// StopNetTrace ends the recording and returns it as a Chrome trace file, with
// the number of events in it.
func (d *DevTools) StopNetTrace(ctx context.Context) ([]byte, int, error) {
	d.mu.Lock()
	t := d.trace
	if t == nil || t.stopping {
		d.mu.Unlock()
		return nil, 0, ErrNoNetTrace
	}
	t.stopping = true
	d.mu.Unlock()
	defer d.dropTrace()

	if err := d.call(ctx, "", "Tracing.end", nil, nil); err != nil {
		return nil, 0, err
	}
	if err := d.awaitTrace(ctx, t); err != nil {
		return nil, 0, err
	}
	// The events are complete, so nothing appends to them any more.
	data, err := json.Marshal(map[string]any{"traceEvents": t.events})
	return data, len(t.events), err
}

// awaitTrace waits until Chrome has sent every event of a stopped recording.
func (d *DevTools) awaitTrace(ctx context.Context, t *netTrace) error {
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	select {
	case <-t.complete:
		return nil
	case <-d.done:
		return errDevToolsClosed
	case <-ctx.Done():
		return fmt.Errorf("waiting for the last events: %w", ctx.Err())
	}
}

func (d *DevTools) dropTrace() {
	d.mu.Lock()
	d.trace = nil
	d.mu.Unlock()
}

// handle records an event of the recording, and reports whether it was one.
// DevTools.mu is held.
func (t *netTrace) handle(msg devToolsMessage) bool {
	switch msg.Method {
	case "Tracing.dataCollected":
		var p struct {
			Value []json.RawMessage `json:"value"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		for _, raw := range p.Value {
			var e struct {
				Cat string `json:"cat"`
			}
			// Chrome adds process names and the like to every trace.
			if json.Unmarshal(raw, &e) == nil && e.Cat == "netlog" {
				t.events = append(t.events, raw)
			}
		}
		return true
	case "Tracing.tracingComplete":
		select {
		case <-t.complete:
		default:
			close(t.complete)
		}
		return true
	}
	return false
}
