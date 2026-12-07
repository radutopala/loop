// Package shellhistory keeps a channel's terminal shell history in Loop's
// database, shared live between its open shells, its threads' and worktree
// threads' among them. A shell's init script
// (see Script) calls `loop history:sync` at each prompt, to store the
// command it ran and add the ones the channel's other shells ran since, and
// again on ↑ or Ctrl+R, so a command typed in one shell is a ↑ away in
// another.
package shellhistory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
)

// Env vars a host shell's session carries: the channel whose history it
// keeps, and the loop binary its init script calls. A Docker shell has
// neither: its API token names its channel, and loop is on its PATH.
const (
	EnvChannel = "LOOP_HISTORY_CHANNEL"
	EnvBin     = "LOOP_BIN"
)

// SyncPath is the API route a shell syncs its history through.
const SyncPath = "/api/shell-history/sync"

// SyncRequest is a shell's history sync: Add, when set, is the command it
// just ran, and After the newest id it already has. ChannelID and Target
// name the history for an owner's host shell; a Docker shell's are its
// container's. A thread's history is its main channel's.
type SyncRequest struct {
	ChannelID string `json:"channel_id,omitempty"`
	Target    string `json:"target,omitempty"`
	Session   string `json:"session"`
	After     int64  `json:"after"`
	Add       string `json:"add,omitempty"`
}

// SyncResponse is what the shell adds to its history: the commands other
// shells ran since After, oldest first, or the newest ones when After is 0.
// Last is the id to send as After next time, and Size how many commands
// the channel's history keeps.
type SyncResponse struct {
	Last     int64    `json:"last"`
	Size     int      `json:"size"`
	Commands []string `json:"commands"`
}

// Sync sends req to the Loop API at apiURL.
func Sync(ctx context.Context, client *http.Client, apiURL string, req SyncRequest) (*SyncResponse, error) {
	body, _ := json.Marshal(req) // a struct of strings and an int always marshals
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+SyncPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("syncing shell history: %s: %s", resp.Status, bytes.TrimSpace(msg))
	}
	var out SyncResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("syncing shell history: %w", err)
	}
	return &out, nil
}

// WriteRecords writes resp the way the init scripts read it: NUL-terminated
// records: the last id, the size, then each command. A command can span lines
// but can't hold a NUL.
func WriteRecords(w io.Writer, resp *SyncResponse) error {
	var b bytes.Buffer
	b.WriteString(strconv.FormatInt(resp.Last, 10))
	b.WriteByte(0)
	b.WriteString(strconv.Itoa(resp.Size))
	b.WriteByte(0)
	for _, c := range resp.Commands {
		b.WriteString(c)
		b.WriteByte(0)
	}
	_, err := w.Write(b.Bytes())
	return err
}
