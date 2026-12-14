package githubapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/radutopala/loop/internal/forge"
)

var _ forge.Forge = (*Client)(nil)

// clock returns the client's time source.
func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// Status returns the PR's head, a summary of its checks and whether it can
// merge.
func (c *Client) Status(ctx context.Context, ref forge.Ref) (*forge.Status, error) {
	env, err := c.TokenEnv(ctx, ref.Dir, ref.Account)
	if err != nil {
		return nil, err
	}
	out, err := c.runner.Run(ctx, ref.Dir, env,
		"pr", "view", strconv.Itoa(ref.Number),
		"--json", "headRefOid,baseRefName,statusCheckRollup,mergeStateStatus,autoMergeRequest,state,isDraft",
	)
	if err != nil {
		return nil, err
	}
	var raw struct {
		HeadRefOid        string `json:"headRefOid"`
		BaseRefName       string `json:"baseRefName"`
		StatusCheckRollup []struct {
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			State      string `json:"state"`
		} `json:"statusCheckRollup"`
		MergeStateStatus string          `json:"mergeStateStatus"`
		AutoMergeRequest json.RawMessage `json:"autoMergeRequest"`
		State            string          `json:"state"`
		IsDraft          bool            `json:"isDraft"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parsing gh pr view output: %w", err)
	}
	st := &forge.Status{
		HeadSHA:    raw.HeadRefOid,
		BaseRef:    raw.BaseRefName,
		MergeState: ghMergeState(raw.MergeStateStatus),
		AutoMerge:  len(raw.AutoMergeRequest) > 0 && string(raw.AutoMergeRequest) != "null",
		Merged:     raw.State == "MERGED",
		Closed:     raw.State == "CLOSED",
	}
	if raw.IsDraft {
		st.MergeState = forge.MergeDraft
	}
	for _, chk := range raw.StatusCheckRollup {
		st.Checks.Total++
		switch ghCheckOutcome(chk.Status, chk.Conclusion, chk.State) {
		case outcomePassed:
			st.Checks.Passed++
		case outcomeFailed:
			st.Checks.Failed++
		case outcomePending:
			st.Checks.Pending++
		}
	}
	return st, nil
}

type checkOutcome int

const (
	outcomeOther checkOutcome = iota
	outcomePassed
	outcomeFailed
	outcomePending
)

// ghCheckOutcome classifies a status-check-rollup entry: a commit status
// has a state, a check run a status and, once completed, a conclusion.
func ghCheckOutcome(status, conclusion, state string) checkOutcome {
	if state != "" {
		switch state {
		case "SUCCESS":
			return outcomePassed
		case "FAILURE", "ERROR":
			return outcomeFailed
		default:
			return outcomePending
		}
	}
	if status != "COMPLETED" {
		return outcomePending
	}
	switch conclusion {
	case "SUCCESS", "NEUTRAL":
		return outcomePassed
	case "FAILURE", "TIMED_OUT", "STARTUP_FAILURE", "ACTION_REQUIRED":
		return outcomeFailed
	default:
		return outcomeOther
	}
}

// ghMergeState normalises gh's mergeStateStatus.
func ghMergeState(s string) string {
	switch s {
	case "CLEAN", "HAS_HOOKS", "UNSTABLE":
		return forge.MergeClean
	case "BLOCKED":
		return forge.MergeBlocked
	case "BEHIND":
		return forge.MergeBehind
	case "DIRTY":
		return forge.MergeConflict
	case "DRAFT":
		return forge.MergeDraft
	default:
		return forge.MergeUnknown
	}
}

// actionsJobRE pulls the run and job ids out of an Actions job link.
var actionsJobRE = regexp.MustCompile(`/actions/runs/(\d+)(?:/job/(\d+))?`)

// FailedChecks returns the PR's failed checks. gh exits non-zero when a
// check failed, so its output is read whatever the exit.
func (c *Client) FailedChecks(ctx context.Context, ref forge.Ref) ([]forge.FailedCheck, error) {
	env, err := c.TokenEnv(ctx, ref.Dir, ref.Account)
	if err != nil {
		return nil, err
	}
	out, runErr := c.runner.Run(ctx, ref.Dir, env,
		"pr", "checks", strconv.Itoa(ref.Number), "--json", "name,bucket,link,workflow",
	)
	if errors.Is(runErr, ErrGhNotInstalled) {
		return nil, runErr
	}
	var raw []struct {
		Name     string `json:"name"`
		Bucket   string `json:"bucket"`
		Link     string `json:"link"`
		Workflow string `json:"workflow"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		if runErr != nil {
			return nil, runErr
		}
		return nil, fmt.Errorf("parsing gh pr checks output: %w", err)
	}
	var failed []forge.FailedCheck
	for _, r := range raw {
		if r.Bucket != "fail" {
			continue
		}
		fc := forge.FailedCheck{Name: r.Name, Group: r.Workflow, URL: r.Link}
		if m := actionsJobRE.FindStringSubmatch(r.Link); m != nil {
			fc.RunID, fc.ID = m[1], m[2]
		}
		failed = append(failed, fc)
	}
	return failed, nil
}

// Log returns the tail of the failed steps' log: the job's when known,
// else the run's. A check outside Actions has none.
func (c *Client) Log(ctx context.Context, ref forge.Ref, fc forge.FailedCheck) (string, error) {
	var args []string
	switch {
	case fc.ID != "":
		args = []string{"run", "view", "--job", fc.ID, "--log-failed"}
	case fc.RunID != "":
		args = []string{"run", "view", fc.RunID, "--log-failed"}
	default:
		return "", nil
	}
	env, err := c.TokenEnv(ctx, ref.Dir, ref.Account)
	if err != nil {
		return "", err
	}
	out, err := c.runner.Run(ctx, ref.Dir, env, args...)
	if err != nil {
		return "", err
	}
	return forge.Tail(string(out)), nil
}

// Rerun re-runs the failed jobs of the check's Actions run.
func (c *Client) Rerun(ctx context.Context, ref forge.Ref, fc forge.FailedCheck) error {
	if fc.RunID == "" {
		return fmt.Errorf("%s isn't an Actions run", fc.Name)
	}
	return c.run(ctx, ref, "run", "rerun", fc.RunID, "--failed")
}

const unresolvedThreadsQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviewThreads(first: 100) {
        nodes {
          id isResolved path line
          comments(first: 100) { nodes { databaseId author { login __typename } body url createdAt } }
        }
      }
    }
  }
}`

// UnresolvedThreads returns the PR's unresolved review threads, among its
// first 100, each with its first 100 comments.
func (c *Client) UnresolvedThreads(ctx context.Context, ref forge.Ref) ([]forge.ReviewThread, error) {
	env, err := c.TokenEnv(ctx, ref.Dir, ref.Account)
	if err != nil {
		return nil, err
	}
	out, err := c.runner.Run(ctx, ref.Dir, env,
		"api", "graphql", "-f", "query="+unresolvedThreadsQuery,
		"-F", "owner={owner}", "-F", "name={repo}", "-F", "number="+strconv.Itoa(ref.Number),
		"--jq", ".data.repository.pullRequest.reviewThreads.nodes",
	)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID         string `json:"id"`
		IsResolved bool   `json:"isResolved"`
		Path       string `json:"path"`
		Line       int    `json:"line"`
		Comments   struct {
			Nodes []struct {
				DatabaseID int64 `json:"databaseId"`
				Author     *struct {
					Login    string `json:"login"`
					Typename string `json:"__typename"`
				} `json:"author"`
				Body      string    `json:"body"`
				URL       string    `json:"url"`
				CreatedAt time.Time `json:"createdAt"`
			} `json:"nodes"`
		} `json:"comments"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parsing gh review threads: %w", err)
	}
	var threads []forge.ReviewThread
	for _, t := range raw {
		if t.IsResolved {
			continue
		}
		th := forge.ReviewThread{ID: t.ID, Path: t.Path, Line: t.Line}
		for _, cm := range t.Comments.Nodes {
			rc := forge.ReviewComment{ID: strconv.FormatInt(cm.DatabaseID, 10), Body: cm.Body, URL: cm.URL, CreatedAt: cm.CreatedAt}
			if cm.Author != nil { // nil for a deleted account
				// A bot's login gets the "[bot]" suffix GitHub's REST API
				// shows, which no user's can have: pr.events.comments.authors
				// names a bot by it.
				login := cm.Author.Login
				if cm.Author.Typename == "Bot" {
					login += "[bot]"
				}
				rc.Author, rc.AuthorID = login, login
			}
			th.Comments = append(th.Comments, rc)
		}
		threads = append(threads, th)
	}
	return threads, nil
}

// CanWrite reports whether the user can push to the repo, reused for ten
// minutes. A login GitHub doesn't know, such as a deleted account's empty
// one, can't.
func (c *Client) CanWrite(ctx context.Context, ref forge.Ref, login string) (bool, error) {
	if login == "" {
		return false, nil
	}
	return c.perms.Get(ref.Dir+"\x00"+ref.Account+"\x00"+login, c.clock(), func() (bool, error) {
		env, err := c.TokenEnv(ctx, ref.Dir, ref.Account)
		if err != nil {
			return false, err
		}
		out, err := c.runner.Run(ctx, ref.Dir, env,
			"api", "repos/{owner}/{repo}/collaborators/"+url.PathEscape(login)+"/permission", "--jq", ".permission")
		if err != nil {
			if strings.Contains(err.Error(), "Not Found") || strings.Contains(err.Error(), "HTTP 404") {
				return false, nil
			}
			return false, err
		}
		// maintain reads as write here, triage as read.
		p := strings.TrimSpace(string(out))
		return p == "admin" || p == "write", nil
	})
}

// UpdateRequired reports whether the PR must take its base's latest
// commits before it can merge: GitHub says it's behind, or the base requires
// PRs to be up to date with it and the head is behind it. GitHub reports
// the latter as blocked while reviews are missing too.
func (c *Client) UpdateRequired(ctx context.Context, ref forge.Ref, st *forge.Status) (bool, error) {
	if st.MergeState == forge.MergeBehind {
		return true, nil
	}
	if st.BaseRef == "" || st.HeadSHA == "" || st.MergeState == forge.MergeConflict || st.MergeState == forge.MergeDraft {
		return false, nil
	}
	env, err := c.TokenEnv(ctx, ref.Dir, ref.Account)
	if err != nil {
		return false, err
	}
	strict, err := c.strict.Get(ref.Dir+"\x00"+ref.Account+"\x00"+st.BaseRef, c.clock(), func() (bool, error) {
		return c.strictBase(ctx, ref, env, st.BaseRef)
	})
	if err != nil || !strict {
		return false, err
	}
	out, err := c.runner.Run(ctx, ref.Dir, env,
		"api", "repos/{owner}/{repo}/compare/"+url.PathEscape(st.BaseRef)+"..."+st.HeadSHA, "--jq", ".behind_by")
	if err != nil {
		return false, err
	}
	behind, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return false, fmt.Errorf("parsing gh compare output: %w", err)
	}
	return behind > 0, nil
}

// strictBase reports whether a ruleset or the branch protection of base
// requires a PR to be up to date with it. Branch protection is only
// readable by admins; another's 403, as no protection's 404, reads as
// none.
func (c *Client) strictBase(ctx context.Context, ref forge.Ref, env []string, base string) (bool, error) {
	out, err := c.runner.Run(ctx, ref.Dir, env,
		"api", "repos/{owner}/{repo}/rules/branches/"+url.PathEscape(base),
		"--jq", `[.[] | select(.type == "required_status_checks") | .parameters.strict_required_status_checks_policy] | any`)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(out)) == "true" {
		return true, nil
	}
	out, err = c.runner.Run(ctx, ref.Dir, env,
		"api", "repos/{owner}/{repo}/branches/"+url.PathEscape(base)+"/protection/required_status_checks", "--jq", ".strict")
	if err != nil {
		if msg := err.Error(); strings.Contains(msg, "HTTP 404") || strings.Contains(msg, "HTTP 403") {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(string(out)) == "true", nil
}

// UpdateBranch merges the base into the PR's head, as the Update branch
// button does, if the head is still head.
func (c *Client) UpdateBranch(ctx context.Context, ref forge.Ref, head string) error {
	env, err := c.TokenEnv(ctx, ref.Dir, ref.Account)
	if err != nil {
		return err
	}
	_, err = c.runner.Run(ctx, ref.Dir, env,
		"api", "-X", "PUT", "repos/{owner}/{repo}/pulls/"+strconv.Itoa(ref.Number)+"/update-branch", "-f", "expected_head_sha="+head)
	return err
}

const mergeSettingsQuery = `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    autoMergeAllowed squashMergeAllowed mergeCommitAllowed rebaseMergeAllowed
  }
}`

// MergeSettings returns whether the repo allows auto-merge and which
// merge methods, reused for ten minutes.
func (c *Client) MergeSettings(ctx context.Context, ref forge.Ref) (forge.MergeSettings, error) {
	return c.settings.Get(ref.Dir+"\x00"+ref.Account, c.clock(), func() (forge.MergeSettings, error) {
		env, err := c.TokenEnv(ctx, ref.Dir, ref.Account)
		if err != nil {
			return forge.MergeSettings{}, err
		}
		// gh repo view --json has no autoMergeAllowed, and the REST repo
		// endpoint leaves the merge flags null without admin rights.
		out, err := c.runner.Run(ctx, ref.Dir, env,
			"api", "graphql", "-f", "query="+mergeSettingsQuery,
			"-F", "owner={owner}", "-F", "name={repo}", "--jq", ".data.repository",
		)
		if err != nil {
			return forge.MergeSettings{}, err
		}
		var raw struct {
			AutoMergeAllowed   bool `json:"autoMergeAllowed"`
			SquashMergeAllowed bool `json:"squashMergeAllowed"`
			MergeCommitAllowed bool `json:"mergeCommitAllowed"`
			RebaseMergeAllowed bool `json:"rebaseMergeAllowed"`
		}
		if err := json.Unmarshal(out, &raw); err != nil {
			return forge.MergeSettings{}, fmt.Errorf("parsing gh merge settings: %w", err)
		}
		s := forge.MergeSettings{AutoMerge: raw.AutoMergeAllowed}
		for _, m := range []struct {
			name string
			on   bool
		}{{"squash", raw.SquashMergeAllowed}, {"merge", raw.MergeCommitAllowed}, {"rebase", raw.RebaseMergeAllowed}} {
			if m.on {
				s.Methods = append(s.Methods, m.name)
			}
		}
		return s, nil
	})
}

// EnableAutoMerge has GitHub merge the PR with method once it can.
func (c *Client) EnableAutoMerge(ctx context.Context, ref forge.Ref, method string) error {
	return c.run(ctx, ref, "pr", "merge", strconv.Itoa(ref.Number), "--auto", "--"+method)
}

// DisableAutoMerge cancels the PR's auto-merge.
func (c *Client) DisableAutoMerge(ctx context.Context, ref forge.Ref) error {
	return c.run(ctx, ref, "pr", "merge", strconv.Itoa(ref.Number), "--disable-auto")
}

// Merge merges the PR now with method.
func (c *Client) Merge(ctx context.Context, ref forge.Ref, method string) error {
	return c.run(ctx, ref, "pr", "merge", strconv.Itoa(ref.Number), "--"+method)
}

// run runs a gh command as ref's account, for its error only.
func (c *Client) run(ctx context.Context, ref forge.Ref, args ...string) error {
	env, err := c.TokenEnv(ctx, ref.Dir, ref.Account)
	if err != nil {
		return err
	}
	_, err = c.runner.Run(ctx, ref.Dir, env, args...)
	return err
}
