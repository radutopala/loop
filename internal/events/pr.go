package events

import "github.com/radutopala/loop/internal/forge"

// PR attention values: what a thread's sidebar pill shows of its PR/MR.
const (
	// PRAttentionFailed is a CI failure that needs the owner: it isn't being
	// fixed automatically.
	PRAttentionFailed = "failed"
	// PRAttentionFixing is a CI failure the thread's agent was sent to fix.
	PRAttentionFixing = "fixing"
	// PRAttentionConflict is a merge conflict with the base, which is always
	// the owner's to resolve.
	PRAttentionConflict = "conflict"
)

// PRFlags is what a thread's sidebar row knows of its PR/MR: its attention
// (a PRAttention*) and its unresolved review threads for the pills, and its
// kind (a forge kind), number and title for the search.
type PRFlags struct {
	Attention         string
	UnresolvedThreads int
	Kind              string
	Number            int
	Title             string
}

// PR reasons: why the watcher acted as it did on the head's failure.
const (
	// PRReasonNotAgent: the head isn't a commit the thread's agent made.
	PRReasonNotAgent = "not_agent_commit"
	// PRReasonAutoFixOff: the checks_failed event is off for the thread.
	PRReasonAutoFixOff = "auto_fix_off"
	// PRReasonMaxAttempts: the fixes sent reached ci.max_attempts.
	PRReasonMaxAttempts = "max_attempts"
	// PRReasonNoNewCommit: the last fix pushed no new commit.
	PRReasonNoNewCommit = "no_new_commit"
	// PRReasonSameFailure: the same failure came back after a fix.
	PRReasonSameFailure = "same_failure"
	// PRReasonInfraRerun: only infrastructure failures; re-run once.
	PRReasonInfraRerun = "infra_rerun"
	// PRReasonInfraAgain: infrastructure failures again after the re-run.
	PRReasonInfraAgain = "infra_again"
	// PRReasonFixSent: the failure went to the agent automatically.
	PRReasonFixSent = "fix_sent"
	// PRReasonFixAsked: the owner sent the failure to the agent.
	PRReasonFixAsked = "fix_asked"
	// PRReasonConflictSent: the conflict with the base went to the agent.
	PRReasonConflictSent = "conflict_sent"
	// PRReasonConflictAsked: the owner sent the conflict to the agent.
	PRReasonConflictAsked = "conflict_asked"
	// PRReasonElsewhere: another thread sharing the PR/MR shows the failure.
	PRReasonElsewhere = "alerted_elsewhere"
)

// PREventSwitch is whether a PR event sends the thread's agent a prompt:
// Enabled for the thread, Default as configured.
type PREventSwitch struct {
	Enabled bool `json:"enabled"`
	Default bool `json:"default"`
}

// PREventData is the payload for channel.pr events: the status of the thread's
// PR (Kind "pr") or MR (Kind "mr"). Events are the thread's PR event
// switches, by event name. MergeArmed is the method "merge
// when ready" was armed with, MergeMethod the one a merge would use now.
// Reason says why the watcher acted as it did on a failure (a PRReason*),
// and CheckoutSHA is the commit the thread's checkout is on. CheckoutUpdated
// is set when the checkout is on the commit Loop updated with the base, and
// so is behind the head that update made.
// UnresolvedThreads counts the PR/MR's unresolved review threads. Alert,
// when set, is a new failure the owner is told of in a notification; a
// merge conflict and review threads show in the sidebar and PR/MR tab only.
// LogID is the newest entry of the thread's PR log, so the PR/MR tab sees
// the log grow.
type PREventData struct {
	ChannelID         string                   `json:"channel_id"`
	Kind              string                   `json:"kind"`
	Number            int                      `json:"number"`
	URL               string                   `json:"url,omitempty"`
	Title             string                   `json:"title,omitempty"`
	HeadSHA           string                   `json:"head_sha"`
	BaseRef           string                   `json:"base_ref,omitempty"`
	Checks            forge.CheckSummary       `json:"checks"`
	Failed            []forge.FailedCheck      `json:"failed,omitempty"`
	MergeState        string                   `json:"merge_state"`
	AutoMerge         bool                     `json:"auto_merge"`
	Merged            bool                     `json:"merged,omitempty"`
	Closed            bool                     `json:"closed,omitempty"`
	MergeArmed        string                   `json:"merge_armed,omitempty"`
	MergeMethods      []string                 `json:"merge_methods,omitempty"`
	MergeMethod       string                   `json:"merge_method,omitempty"`
	Attention         string                   `json:"pr_attention"`
	Events            map[string]PREventSwitch `json:"events,omitempty"`
	Attempts          int                      `json:"attempts"`
	MaxAttempts       int                      `json:"max_attempts"`
	Reason            string                   `json:"reason,omitempty"`
	CheckoutSHA       string                   `json:"checkout_sha,omitempty"`
	CheckoutUpdated   bool                     `json:"checkout_updated,omitempty"`
	UnresolvedThreads int                      `json:"unresolved_threads,omitempty"`
	Alert             string                   `json:"alert,omitempty"`
	LogID             int64                    `json:"log_id,omitempty"`
	// CheckedAt is when the watcher last polled the PR/MR, and NextCheckAt
	// when it polls it next, in Unix milliseconds: 0 for none scheduled.
	// Events fire on a poll.
	CheckedAt   int64 `json:"checked_at,omitempty"`
	NextCheckAt int64 `json:"next_check_at,omitempty"`
}
