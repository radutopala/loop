package prwatch

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/radutopala/loop/internal/config"
	"github.com/radutopala/loop/internal/db"
	"github.com/radutopala/loop/internal/events"
	"github.com/radutopala/loop/internal/forge"
)

// ReplyMark ends each reply the agent posts on the PR/MR, so its replies
// aren't sent back to it: it posts them as the owner.
const ReplyMark = "<!-- loop-agent -->"

// PromptData is what a PR event's prompt can use.
type PromptData struct {
	// Label names the PR/MR: "PR #12" or "MR !12".
	Label  string
	Number int
	URL    string
	Title  string
	// Branch is the PR/MR's branch, Base the one it merges into.
	Branch  string
	Base    string
	HeadSHA string
	// Failures are the failed checks with their logs (checks_failed).
	Failures string
	// RerunCommand re-runs the failed checks (checks_failed).
	RerunCommand string
	// Comments are the review threads with new comments (comments).
	Comments string
}

// builtinPrompts are each event's text when the config has none.
// One line per paragraph: the chat renders each newline as a line break.
var builtinPrompts = map[string]string{
	config.PREventChecksFailed: "CI failed on {{short .HeadSHA}} for {{.Label}}.\n{{.Failures}}\n" +
		"Fix the cause, commit and push. If the failure is unrelated to this branch " +
		"(flaky test, infra, base branch), don't change code — re-run it with {{.RerunCommand}} and say why.\n",
	config.PREventConflict: "{{.Label}} conflicts with {{.Base}}.\n\n" +
		"Merge the latest {{.Base}} into {{.Branch}}, resolve the conflicts, run the tests, commit and push. " +
		"If both sides changed the same behaviour and the right result isn't clear, don't guess: stop and say what needs deciding.\n",
	config.PREventComments: "New review comments on {{.Label}}:\n{{.Comments}}\n" +
		"Address each: where it's right, change the code, commit and push. " +
		"Reply on its thread with what you did, or why you didn't.\n",
}

// promptFuncs are the functions a prompt can call.
var promptFuncs = template.FuncMap{"short": short}

// renderPrompt executes text as a template on data.
func renderPrompt(event, text string, data PromptData) (string, error) {
	tmpl, err := template.New(event).Funcs(promptFuncs).Parse(text)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

// promptText is the event's prompt on data: the config's text, else the
// built-in one. When the config's can't be read or doesn't render, the
// built-in text is used and the thread told why.
func (w *Watcher) promptText(ctx context.Context, t *Target, channelID, event string, data PromptData) string {
	if c := t.PR.Events.Event(event); c.Custom() {
		text, err := w.ReadPrompt(event, c)
		if err == nil {
			text, err = renderPrompt(event, text, data)
		}
		if err == nil {
			return text
		}
		w.Notice(ctx, channelID, fmt.Sprintf("The %s prompt in the config couldn't be used, so the built-in one was sent: %v", event, err))
	}
	// The built-in texts only use PromptData's fields: they always render.
	text, _ := renderPrompt(event, builtinPrompts[event], data)
	return text
}

// promptData is the prompt data of the PR/MR at ci.
func promptData(t *Target, ci *forge.Status) PromptData {
	return PromptData{
		Label:   label(t),
		Number:  t.Ref.Number,
		URL:     t.URL,
		Title:   t.Title,
		Branch:  t.Branch,
		Base:    ci.BaseRef,
		HeadSHA: ci.HeadSHA,
	}
}

// busy reports whether the thread's agent is working or has a prompt
// queued: an event waits for it, and is looked at again once it ends.
func (w *Watcher) busy(e *entry) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return e.running || e.fix == fixQueued
}

// sendPrompt sends an event's prompt to the agent, for reason: the thread
// shows a fix in flight until its run ends, and it counts toward
// max_attempts.
func (w *Watcher) sendPrompt(ctx context.Context, e *entry, st *db.PRState, prompt, reason string) {
	st.Attempts++
	st.Attention, st.Reason = events.PRAttentionFixing, reason
	st.Watching = true
	w.queued(e)
	w.Enqueue(ctx, st.ChannelID, prompt)
}

// queued marks the thread's prompt as queued.
func (w *Watcher) queued(e *entry) {
	w.mu.Lock()
	e.fix = fixQueued
	w.mu.Unlock()
}

// conflict sends the conflict to the agent, once per head, and reports
// whether it did. It's sent for the agent's own head, within max_attempts,
// once the agent is idle.
func (w *Watcher) conflict(ctx context.Context, e *entry, t *Target, ci *forge.Status, st *db.PRState, agent bool) bool {
	if !agent || !eventOn(t, st, config.PREventConflict) || st.ConflictSentSHA == ci.HeadSHA ||
		st.Attempts >= t.PR.MaxAttempts || w.busy(e) {
		return false
	}
	st.ConflictSentSHA = ci.HeadSHA
	st.Failed = nil
	w.sendPrompt(ctx, e, st, w.promptText(ctx, t, st.ChannelID, config.PREventConflict, promptData(t, ci)), events.PRReasonConflictSent)
	return true
}

// clearConflict forgets the conflict sent once the forge reports the
// PR/MR doesn't conflict. Unknown doesn't count: GitHub reports it while
// it works the merge state out, after a push.
func clearConflict(st *db.PRState, ci *forge.Status) {
	if ci.MergeState != forge.MergeConflict && ci.MergeState != forge.MergeUnknown {
		st.ConflictSentSHA = ""
	}
}

// comments sends the agent the review threads with new comments, once a
// poll finds none newer, so a review goes as one prompt. Only comments by
// people who can push count; the agent's own replies don't. They're sent
// for the agent's own head, once the agent is idle.
func (w *Watcher) comments(ctx context.Context, e *entry, t *Target, f forge.Forge, ci *forge.Status, st *db.PRState, threads []forge.ReviewThread, agent bool) {
	if !eventOn(t, st, config.PREventComments) {
		return
	}
	fresh, newest := w.freshThreads(ctx, t, f, st, threads)
	if len(fresh) == 0 {
		return
	}
	if !newest.Equal(st.CommentsSeenAt) {
		// More may be on the way: wait for a poll that finds none.
		st.CommentsSeenAt = newest
		st.Watching = true
		return
	}
	if !agent || w.busy(e) {
		return
	}
	st.CommentsSentAt = newest
	data := promptData(t, ci)
	data.Comments = formatThreads(fresh)
	prompt := w.promptText(ctx, t, st.ChannelID, config.PREventComments, data) +
		fmt.Sprintf("\nEnd each reply you post on %s with %s, so it isn't sent back to you.\n", label(t), ReplyMark)
	w.queued(e)
	w.Enqueue(ctx, st.ChannelID, prompt)
}

// freshThreads returns the threads with comments newer than the last sent,
// with the comments that count, and the newest of those.
func (w *Watcher) freshThreads(ctx context.Context, t *Target, f forge.Forge, st *db.PRState, threads []forge.ReviewThread) ([]forge.ReviewThread, time.Time) {
	var fresh []forge.ReviewThread
	newest := st.CommentsSentAt
	writers := map[string]bool{}
	isNew := func(c forge.ReviewComment) bool {
		return c.CreatedAt.After(st.CommentsSentAt) && !strings.Contains(c.Body, ReplyMark)
	}
	for _, th := range threads {
		if !slices.ContainsFunc(th.Comments, isNew) {
			continue
		}
		var keep []forge.ReviewComment
		sent := false
		for _, c := range th.Comments {
			if strings.Contains(c.Body, ReplyMark) || !w.canWrite(ctx, f, t, st.ChannelID, c.AuthorID, writers) {
				continue
			}
			keep = append(keep, c)
			if isNew(c) {
				sent = true
				if c.CreatedAt.After(newest) {
					newest = c.CreatedAt
				}
			}
		}
		if sent {
			th.Comments = keep
			fresh = append(fresh, th)
		}
	}
	return fresh, newest
}

// canWrite reports whether the author can push to the repo, asking the
// forge once per author; one that can't be asked can't.
func (w *Watcher) canWrite(ctx context.Context, f forge.Forge, t *Target, channelID, author string, known map[string]bool) bool {
	if ok, seen := known[author]; seen {
		return ok
	}
	ok, err := f.CanWrite(ctx, t.Ref, author)
	if err != nil {
		w.Logger.Warn("pr: checking a reviewer's access", "channel_id", channelID, "author", author, "error", err)
	}
	known[author] = ok
	return ok
}

// formatThreads is the threads as a prompt shows them: where each is, its
// link and its comments.
func formatThreads(threads []forge.ReviewThread) string {
	var b strings.Builder
	for _, th := range threads {
		b.WriteString("\n")
		where := "On the whole change"
		if th.Path != "" {
			where = th.Path
			if th.Line > 0 {
				where += fmt.Sprintf(":%d", th.Line)
			}
		}
		b.WriteString(where)
		if u := th.Comments[len(th.Comments)-1].URL; u != "" {
			fmt.Fprintf(&b, " (%s)", u)
		}
		b.WriteString(":\n")
		for _, c := range th.Comments {
			author := c.Author
			if author == "" {
				author = "someone"
			}
			fmt.Fprintf(&b, "> **%s:** %s\n", author, strings.ReplaceAll(strings.TrimSpace(c.Body), "\n", "\n> "))
		}
	}
	return b.String()
}
