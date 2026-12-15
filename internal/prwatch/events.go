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

// promptText is the event's prompt on data, below a heading naming the
// event: the config's text, else the built-in one. When the config's can't
// be read or doesn't render, the built-in text is used and the thread told
// why.
func (w *Watcher) promptText(ctx context.Context, t *Target, channelID, event string, data PromptData) string {
	if c := t.PR.Events.Event(event); c.Custom() {
		text, file, err := w.ReadPrompt(event, c)
		if err == nil {
			text, err = renderPrompt(event, text, data)
		}
		if err == nil {
			return promptHeading(event, file) + text
		}
		w.Notice(ctx, channelID, fmt.Sprintf("The %s prompt in the config couldn't be used, so the built-in one was sent: %v", event, err))
	}
	// The built-in texts only use PromptData's fields: they always render.
	text, _ := renderPrompt(event, config.PREventBuiltinPrompt(event), data)
	return promptHeading(event, "") + text
}

// promptHeading is the first line of an event's prompt, as a prompt
// shortcut's: #event, and the file the text was read from, if any.
func promptHeading(event, file string) string {
	if file == "" {
		return "#" + event + "\n"
	}
	return "#" + event + " (" + file + ")\n"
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

// sendPrompt sends event's prompt on head sha to the agent, for reason,
// and logs it as text: the thread shows a fix in flight until its run
// ends, and it counts toward max_attempts.
func (w *Watcher) sendPrompt(ctx context.Context, e *entry, st *db.PRState, event, sha, prompt, reason, text string) {
	st.Attempts++
	st.Attention, st.Reason = events.PRAttentionFixing, reason
	st.Watching = true
	w.queued(e)
	w.record(ctx, st, event, sha, text, w.Enqueue(ctx, st.ChannelID, prompt))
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
	w.sendPrompt(ctx, e, st, config.PREventConflict, ci.HeadSHA, w.promptText(ctx, t, st.ChannelID, config.PREventConflict, promptData(t, ci)), events.PRReasonConflictSent,
		fmt.Sprintf("Sent the merge conflict with %s to the agent.", ci.BaseRef))
	return true
}

// update brings the base's latest commits into the agent's head when the
// base requires it before a merge, as the forge's update button does, once
// per head. It waits while the agent works, as the agent may be about to
// push, leaves a conflict to the conflict event and a PR/MR the forge would
// merge as it is be.
func (w *Watcher) update(ctx context.Context, e *entry, t *Target, f forge.Forge, ci *forge.Status, st *db.PRState, agent bool) {
	if !agent || !eventOn(t, st, config.PREventBehind) || st.UpdateSentSHA == ci.HeadSHA ||
		ci.MergeState == forge.MergeConflict || ci.MergeState == forge.MergeClean ||
		st.Attention == events.PRAttentionFixing || w.busy(e) {
		return
	}
	need, err := f.UpdateRequired(ctx, t.Ref, ci)
	if err != nil {
		w.Logger.Warn("pr: checking whether the branch is behind", "channel_id", st.ChannelID, "error", err)
		return
	}
	if !need {
		return
	}
	st.UpdateSentSHA = ci.HeadSHA
	if err := f.UpdateBranch(ctx, t.Ref, ci.HeadSHA); err != nil {
		w.Logger.Warn("pr: updating the branch", "channel_id", st.ChannelID, "error", err)
		w.notice(ctx, st, config.PREventBehind, ci.HeadSHA, fmt.Sprintf("Updating %s with %s failed: %v", label(t), ci.BaseRef, err))
		return
	}
	st.UpdatedFromSHA = ci.HeadSHA
	st.Watching = true
	w.notice(ctx, st, config.PREventBehind, ci.HeadSHA, fmt.Sprintf("Loop updated %s with the latest %s.", label(t), ci.BaseRef))
}

// adoptUpdate counts the head an update by Loop made as the agent's, on the
// first poll that sees the head move off the one updated, so its checks
// and merge when ready carry on as for the agent's own commits.
func adoptUpdate(st *db.PRState, ci *forge.Status) {
	if st.UpdatedFromSHA == "" || ci.HeadSHA == "" || ci.HeadSHA == st.UpdatedFromSHA {
		return
	}
	if !slices.Contains(st.AgentSHAs, ci.HeadSHA) {
		st.AgentSHAs = addSHA(st.AgentSHAs, ci.HeadSHA)
	}
	st.UpdatedFromSHA = ""
}

// pullUpdate pulls the head Loop's update made into the thread's checkout,
// once per head, while the agent is idle: the checkout is then where the
// agent left it, at the head updated. A pull that fails is told in the
// thread, for the owner to pull.
func (w *Watcher) pullUpdate(ctx context.Context, e *entry, st *db.PRState, ci *forge.Status) {
	w.mu.Lock()
	tried := e.pulled == ci.HeadSHA
	w.mu.Unlock()
	if tried || w.busy(e) {
		return
	}
	from := w.Head(ctx, st.ChannelID)
	if !checkoutUpdated(st, from, ci.HeadSHA) {
		return
	}
	w.mu.Lock()
	e.pulled = ci.HeadSHA
	w.mu.Unlock()
	if err := w.Pull(ctx, st.ChannelID, from, ci.HeadSHA); err != nil {
		w.Logger.Warn("pr: pulling the update into the checkout", "channel_id", st.ChannelID, "error", err)
		w.notice(ctx, st, config.PREventBehind, ci.HeadSHA, fmt.Sprintf("Pulling the update into the checkout failed: %v", err))
		return
	}
	w.record(ctx, st, config.PREventBehind, ci.HeadSHA, "Loop pulled the update into the checkout.", "")
}

// checkoutUpdated reports whether the checkout is on the commit Loop updated
// with the base, and head is the commit that update made: the checkout is
// behind only because of Loop's update, which adoptUpdate counted as the
// agent's.
func checkoutUpdated(st *db.PRState, checkout, head string) bool {
	return checkout != "" && checkout != head && checkout == st.UpdateSentSHA &&
		slices.Contains(st.AgentSHAs, head)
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
	w.record(ctx, st, config.PREventComments, ci.HeadSHA, fmt.Sprintf("Sent %s to the agent.", plural(len(fresh), "review thread")), w.Enqueue(ctx, st.ChannelID, prompt))
}

// freshThreads returns the threads with comments newer than the last sent,
// with the comments that count (by a listed author or one with write
// access), and the newest of those.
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
			if strings.Contains(c.Body, ReplyMark) || !w.trusted(ctx, f, t, st.ChannelID, c, writers) {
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

// trusted reports whether the comment's author is one of the comments
// event's authors or can push to the repo.
func (w *Watcher) trusted(ctx context.Context, f forge.Forge, t *Target, channelID string, c forge.ReviewComment, known map[string]bool) bool {
	listed := slices.ContainsFunc(t.PR.Events.Comments.Authors, func(a string) bool {
		return c.Author != "" && strings.EqualFold(a, c.Author)
	})
	return listed || w.canWrite(ctx, f, t, channelID, c.AuthorID, known)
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
