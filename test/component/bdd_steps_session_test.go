//go:build component

package component

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/transcript"
)

// seededTurn is a turn seedTurnInSession wrote, for its transcript.
type seededTurn struct {
	prompt, reply string
	// uuid is the reply's place in its session's transcript.
	uuid string
}

// writeSessionTranscript puts the current channel on session sessionID and
// writes that session's transcript where Claude Code keeps it, as runs
// leave it: the turns seeded in it so far, then a later turn of prompt and
// reply. A fork or a rewind at a seeded reply copies it, cut there.
func (tc *TestContext) writeSessionTranscript(sessionID, prompt, reply string) error {
	if len(tc.SeededTurns) == 0 {
		return fmt.Errorf("no turn seeded in a session; use 'the current channel has a finished turn ... in session' first")
	}
	store, closeDB, err := daemonStore()
	if err != nil {
		return err
	}
	defer closeDB()
	ctx := context.Background()
	ch, err := store.GetChannel(ctx, tc.ChannelID)
	if err != nil || ch == nil {
		return fmt.Errorf("looking up channel %s: %v", tc.ChannelID, err)
	}
	if err := store.UpdateSessionID(ctx, tc.ChannelID, sessionID); err != nil {
		return fmt.Errorf("setting the channel's session: %w", err)
	}
	path, err := daemonTranscriptPath(ch.DirPath, sessionID)
	if err != nil {
		return err
	}

	turns := append(append([]seededTurn{}, tc.SeededTurns...), seededTurn{prompt: prompt, reply: reply, uuid: "bdd-later-reply"})
	var b strings.Builder
	parent := ""
	stamp := time.Now().UTC().Add(-time.Hour)
	line := func(typ, uuid, role string, content any) error {
		stamp = stamp.Add(time.Second)
		entry := map[string]any{
			"type": typ, "uuid": uuid, "parentUuid": parent, "sessionId": sessionID,
			"timestamp": stamp.Format(time.RFC3339Nano),
			"message":   map[string]any{"role": role, "content": content},
		}
		data, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		b.Write(data)
		b.WriteByte('\n')
		parent = uuid
		return nil
	}
	for i, t := range turns {
		if err := line("user", fmt.Sprintf("bdd-prompt-%d", i), "user", t.prompt); err != nil {
			return err
		}
		if err := line("assistant", t.uuid, "assistant", []map[string]string{{"type": "text", "text": t.reply}}); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating the transcript dir: %w", err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("writing the transcript: %w", err)
	}
	tc.CreatedTranscripts = append(tc.CreatedTranscripts, path)
	tc.SourceSessionID = sessionID
	return nil
}

// assertForkCutAtReply checks the current channel's fork thread, the one
// named "<channel> (fork)", is on a session of its own whose transcript, in
// the channel's project, ends at the last reply seeded.
func (tc *TestContext) assertForkCutAtReply() error {
	store, closeDB, err := daemonStore()
	if err != nil {
		return err
	}
	defer closeDB()
	ctx := context.Background()
	src, err := store.GetChannel(ctx, tc.ChannelID)
	if err != nil || src == nil {
		return fmt.Errorf("looking up channel %s: %v", tc.ChannelID, err)
	}
	ids, err := store.ListChannelIDsByParentID(ctx, tc.ChannelID)
	if err != nil {
		return fmt.Errorf("listing the channel's threads: %w", err)
	}
	for _, id := range ids {
		th, err := store.GetChannel(ctx, id)
		if err != nil {
			return fmt.Errorf("looking up thread %s: %w", id, err)
		}
		if th != nil && th.Name == src.Name+" (fork)" {
			return tc.assertSessionCutAtReply(th.ChannelID, src.DirPath, th.SessionID)
		}
	}
	return fmt.Errorf("no thread %q under %s", src.Name+" (fork)", tc.ChannelID)
}

// assertRewoundCutAtReply checks the current channel moved off the session
// it was on to one whose transcript ends at the last reply seeded.
func (tc *TestContext) assertRewoundCutAtReply() error {
	store, closeDB, err := daemonStore()
	if err != nil {
		return err
	}
	defer closeDB()
	ch, err := store.GetChannel(context.Background(), tc.ChannelID)
	if err != nil || ch == nil {
		return fmt.Errorf("looking up channel %s: %v", tc.ChannelID, err)
	}
	return tc.assertSessionCutAtReply(tc.ChannelID, ch.DirPath, ch.SessionID)
}

// assertOnSession checks the current channel is on session sessionID.
func (tc *TestContext) assertOnSession(sessionID string) error {
	store, closeDB, err := daemonStore()
	if err != nil {
		return err
	}
	defer closeDB()
	ch, err := store.GetChannel(context.Background(), tc.ChannelID)
	if err != nil || ch == nil {
		return fmt.Errorf("looking up channel %s: %v", tc.ChannelID, err)
	}
	if ch.SessionID != sessionID {
		return fmt.Errorf("channel %s is on session %q, want %q", tc.ChannelID, ch.SessionID, sessionID)
	}
	return nil
}

// assertSessionCutAtReply checks channelID's session sessionID is its own,
// not the one the transcript was seeded in, and that its transcript in
// projectDir ends at the last reply seeded.
func (tc *TestContext) assertSessionCutAtReply(channelID, projectDir, sessionID string) error {
	if sessionID == "" || sessionID == tc.SourceSessionID {
		return fmt.Errorf("channel %s is on session %q, want a copy of %q", channelID, sessionID, tc.SourceSessionID)
	}
	path, err := daemonTranscriptPath(projectDir, sessionID)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading the copy: %w", err)
	}
	tc.CreatedTranscripts = append(tc.CreatedTranscripts, path)
	entries, _ := transcript.Parse(data)
	want := tc.SeededTurns[len(tc.SeededTurns)-1].uuid
	if len(entries) == 0 || entries[len(entries)-1].UUID != want {
		return fmt.Errorf("the copy %s doesn't end at reply %s:\n%s", sessionID, want, data)
	}
	return nil
}

// daemonStore opens the daemon's database; call the func it returns to
// close it.
func daemonStore() (*db.SQLiteStore, func(), error) {
	sqlDB, err := openDaemonDB()
	if err != nil {
		return nil, nil, err
	}
	return db.NewSQLiteStoreFromDB(sqlDB), func() { _ = sqlDB.Close() }, nil
}

// daemonTranscriptPath is where the daemon finds session sessionID run in
// projectDir: under its own home, which scripts/test-component.sh exports.
func daemonTranscriptPath(projectDir, sessionID string) (string, error) {
	home := os.Getenv("LOOP_HOME")
	if home == "" {
		return "", fmt.Errorf("LOOP_HOME is not set; scripts/test-component.sh exports the daemon's home")
	}
	return transcript.Path(home, projectDir, sessionID)
}
