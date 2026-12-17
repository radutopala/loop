---
title: PR Watching
---
Loop watches the checks, merge state and review threads of a thread's pull request (GitHub) or merge request (GitLab). Events on it send the thread's agent a prompt: failed checks on a commit the agent made, and, when you turn them on, a merge conflict with the base and new review comments (see [Events](#events)). A failure the agent isn't sent lights a red `ci` pill on the thread, and such a merge conflict a red `cnf` pill, so you know it needs you. Unresolved review threads on the PR/MR light a yellow `cmt` pill. Hovering the thread says why each pill is lit. You can also arm **merge when ready**, so the PR/MR merges once its checks pass.

**Related docs:** [Git Panel](git.md) | [Sidebar](sidebar.md) | [Configuration — PR watching](configuration.md#pr-watching) | [HTTP API — PR watching](api.md#pr-watching) | [Events — `channel.pr`](events.md#channelpr)

---

## What gets watched

A thread is watched once its branch has a PR/MR. Lookups run through `gh` for GitHub and `glab api` (GitLab's REST API) for GitLab, under the same account the [PR lookup](api.md#get-apichannelsidpr) uses: `github.gh_user` or `gitlab.glab_config_dir`. A machine without `gh` or `glab` watches nothing.

Loop polls the PR/MR every `pr.poll_sec` seconds (30 by default) while any of these holds:

- its checks are running;
- a fix is in flight;
- a merge is armed;
- a commit or an agent run happened in the last two minutes, so a push is likely.

Otherwise an open PR/MR is polled every `pr.idle_poll_sec` seconds (300 by default), so a merge conflict caused by its base moving, or a push from elsewhere, is seen while the thread is idle. A change to a thread's `pr` config (in Settings, its project config, or the file by hand) has its open PR/MR polled within a few seconds, so an event turned on acts on the PR/MR as it is now. A merged or closed one is left alone until the thread's next commit, agent run or PR lookup. What Loop knows about each thread (the attempts, the agent's commits, an armed merge) is kept in the database, so a daemon restart picks up where it left off.

Loop acts only once all of a head's checks are done.

## Events

Each event but `behind` has a switch and a prompt:

| Event | On by default | Sends the agent |
|---|---|---|
| `checks_failed` | yes | The failed checks on its own commit, with the tail of each failed log (up to five checks). |
| `conflict` | no | A merge conflict with the base on its own commit, asking it to merge the base and resolve it. |
| `comments` | no | New review comments from people who can push to the repo, and from the reviewers `authors` names (Copilot's review by default), asking it to address each and reply on its thread. |
| `behind` | no | Nothing: Loop updates its own commit with the base itself, when the base requires the PR/MR up to date (see [Branch behind its base](#branch-behind-its-base)). |

`pr.events` in the config sets them (see [Configuration](#configuration)), and the PR/MR tab's toggles override them per thread. A prompt goes only for a head the thread's agent made, and waits while the agent is running: an event seen mid-run is sent once the run ends. Every prompt comes from `loop-pr`, and starts with a line naming its event, as a prompt shortcut's does: `#checks_failed`, `#conflict` or `#comments`, followed by the file the text was read from when a `prompt_path` applies (`#comments (<file>)`). The thread shows `ci…` while the agent works on a failure or a conflict.

### Your own prompts

Each event's text can be replaced, with `prompt` for the text itself or `prompt_path` for a file. A global `prompt_path` names a file under `~/.loop/pr-events/`. A project's is looked up in the project's own `.loop/pr-events/` first, then in `~/.loop/pr-events/`; a worktree thread looks in its main checkout's. The path can't leave either dir. In Settings, an empty event prompt shows the built-in text, or in a project the global one, and **Start from the built-in one** (**Start from the global one**) copies it in to edit. Left empty, the built-in text keeps following Loop's updates. When a `prompt_path` applies, the empty prompt names the file that's sent instead. Settings' History keeps each revision of the `pr-events/` files, global and project. The text is a Go [template](https://pkg.go.dev/text/template) with these fields:

| Field | Holds |
|---|---|
| `.Label` | `PR #342` or `MR !57` |
| `.Number`, `.URL`, `.Title` | The PR/MR's number, link and title |
| `.Branch`, `.Base` | The head branch and the base branch |
| `.HeadSHA` | The head commit; `{{short .HeadSHA}}` gives its first seven characters |
| `.Failures` | `checks_failed`: the failed checks and their logs |
| `.RerunCommand` | `checks_failed`: the command that re-runs the failed checks, if the forge has one |
| `.Comments` | `comments`: the review threads with new comments, each with its file, line, link and comments |

For example, in `~/.loop/pr-events/conflict.md`:

```
{{.Label}} ({{.Title}}) conflicts with {{.Base}}. Rebase {{.Branch}} on {{.Base}}, run make test, then force-push.
```

When the file can't be read or the template doesn't render, Loop sends the built-in text and posts a notice in the thread saying why.

### Conflicts

A conflict goes to the agent once per head, and counts toward `pr.max_attempts`. If the agent pushes nothing that resolves it, the next poll lights the `cnf` pill instead, as it does with `conflict` off. A new head that still conflicts is sent again.

### Review comments

Only comments by people with write access to the repo count, so a drive-by comment doesn't start a run. Reviewers who can't push, such as review bots, are let in by `pr.events.comments.authors`: a list of usernames, a GitHub bot named by its login with `[bot]` appended, which no user's login can have. It holds `copilot-pull-request-reviewer[bot]`, GitHub's Copilot code review, by default; a layer's list replaces the outer one's, and `[]` leaves only people with write access. Like the rest of `pr`, a project's list applies once you trust the project's config. A review comes in as several comments, so Loop waits for a poll that finds nothing newer and sends them in one prompt. The prompt asks the agent to end each reply it posts with `<!-- loop-agent -->`, a marker that hides in the forge's view, so its own replies aren't sent back to it. Comments don't count toward `pr.max_attempts`.

### Branch behind its base

Where the base requires a PR/MR to be up to date before it merges, the `behind` event has Loop update it with the base, as the forge's button does: GitHub's **Update branch**, which merges the base into the head, or GitLab's **Rebase**. On GitHub Loop asks whether the base requires it, through a ruleset or branch protection, and compares the head with the base, as GitHub shows a PR it blocks for another reason too, such as a missing approval, as blocked and not behind. On GitLab it goes by the MR's own `need_rebase`, which shows only where the project's merge method needs it.

The update is for a head the thread's agent made, once per head, and waits while the agent runs. A conflict is left to the `conflict` event and a PR/MR the forge would merge as it is is left be. The thread gets a notice of the update, or of why it failed. The head the update makes counts as the agent's, so failed checks on it go to the agent and **Merge when ready** stays armed. The agent gets no prompt, and an update doesn't count toward `pr.max_attempts`.

Once the forge shows the update's head, Loop pulls it into the thread's checkout while the agent is idle, so the agent's next commit builds on it: it fetches the branch from its remote and moves the checkout to the head with `git reset --keep`, keeping uncommitted changes. It pulls only a checkout still at the commit it updated, once per head, and leaves it be when an uncommitted change would be lost; the thread then gets a notice of why, and the [Git panel](#the-git-panel) says the checkout is behind.

### A known limit

A `checks_failed` prompt of your own that starts a [workflow](workflows.md) instead of fixing in the thread looks, to the guards, like a fix that pushed nothing, so the next failure stops the fixes.

## Whose commit failed

A commit counts as the agent's when the thread's checkout moved to it while the agent was running, or within 15 seconds after the run ended. Every other commit is yours: one you pushed by hand, a merge from the base branch, a push from another machine.

## What happens on a failure

| Failure | What Loop does |
|---|---|
| On the agent's commit, `checks_failed` on | Sends the agent a message from `loop-pr` that names the PR/MR, the commit and the failed checks, with the tail of each failed log (up to five checks). The thread shows `ci…` while the agent works on it. |
| On someone else's commit | Lights the `ci` pill. Nothing is sent. |
| `checks_failed` off for the thread | Lights the `ci` pill. |
| Only infrastructure failures (GitLab runner failures such as `runner_system_failure`) | Re-runs the failed jobs once for that head, with a notice in the thread. If they fail again, it lights the `ci` pill. |

Every failure a pill lights also adds a notification ("PR #342: lint failed", "MR !57: test failed"). That bumps the unread count and fires the desktop notification, even when you aren't viewing the thread.

Threads without their own worktree share their channel's checkout, so the channel and those threads all watch the same PR/MR. A failure still lights one `ci` pill and adds one notification, not one per thread. Both go to the thread whose agent pushed the failing commit. If no thread's agent pushed it, they go to the first thread that sees the failure. The other threads keep their pill off, and their PR/MR tab lists the failed checks and says another thread shows the failure. If that thread is deleted, the next of them to poll the PR/MR shows the failure instead. A new failing commit is shown once again.

### Guards

Loop stops sending failures to the agent, lights the `ci` pill and posts a notice in the thread when:

- the checks still fail after `pr.max_attempts` fixes (3 by default);
- the last fix pushed no new commit;
- the same failure, with the same logs, came back after a fix.

The attempt count resets when the checks pass.

### Clearing

The `ci` and `ci…` pills clear when the checks pass, when the PR/MR is merged or closed, and when a new head's checks start running.

## Merge conflicts

When the PR/MR conflicts with its base (GitHub's `DIRTY`, GitLab's `conflict`), the PR/MR tab shows "Merge conflicts with main." It takes precedence over failing checks, which GitHub doesn't run on a conflicting PR. With the `conflict` event on and the agent's commit at the head, Loop sends the conflict to the agent (see [Conflicts](#conflicts)). Otherwise it's yours to resolve: the thread's `cnf` pill lights and no notification is raised. When the event is on but the head isn't the agent's, or `pr.max_attempts` is reached, the tab's **Why** says so and the history gets one entry for it. **Fix it** sends the conflict to the agent anyway. The pill clears once the PR/MR no longer conflicts.

## Unresolved review threads

Each poll of an open PR/MR also counts its unresolved review threads: GitHub review threads not marked resolved, or GitLab discussions with a resolvable note not yet resolved (the first 100 of either). They raise no notification: they light the yellow `cmt` pill, show their count in the thread's hover popup and the Git panel's PR/MR tab until they're resolved. With the `comments` event on, new comments in them also go to the agent (see [Review comments](#review-comments)).

## The Git panel

When the thread's branch has a PR/MR, the Git panel gets a **PR** tab (**MR** on GitLab). Its label carries the state, so it reads from any other tab: `PR ⚠` (a merge conflict), `PR ✗ 2`, `PR ◌ 3/7`, `PR ✓`, `PR merged` or `PR closed`. The tab shows:

- **The chip.** It reads `PR #342` or `MR !57`, then the state: `⚠ conflicts`, `✓ checks`, `✗ 2 failing`, `◌ 3/7 running`, `merging when ready`, `merged` or `closed`. Clicking it opens the PR/MR. Below it are the check counts, the head commit, when Loop last checked the PR/MR and checks it next (its events fire on a check, so this is when one can next fire), and the count of unresolved review threads, which links to the PR/MR.
- **A stale checkout.** When the thread's checkout is at another commit than the head, the tab says so: the head was pushed from elsewhere, or the checkout has commits not pushed yet. Loop sends no event for a head pushed from elsewhere. A checkout behind only because Loop [updated the branch](#branch-behind-its-base) says that instead, until Loop pulls the update in.
- **Why.** What the watcher last did about the failure, and why (see the table below).
- **Send failed checks**, **Send conflicts** and **Send review comments.** Each toggle overrides its event's `enabled` for the thread. Its label shows the config's default when the thread differs from it, and flipping it back to the default clears the override.
- **Fix attempts.** The prompts sent for failures and conflicts on this PR/MR, out of `pr.max_attempts`.
- **Fix it.** Sends the merge conflict, else the current failure, to the agent now, whoever made the commit and whatever the guards say.
- **Re-run failed.** Re-runs the failed checks on the forge: each failed GitHub workflow run once, or each failed GitLab job.
- **Merge when ready**, **Cancel auto-merge** and **Merge now.** Each button shows the merge method it uses.
- **The failed checks.** Each one links to its job on the forge, and **Log** shows the tail of its log. A runner failure is marked `(runner)`.
- **History.** What Loop did on this PR/MR, newest first: each prompt it sent the agent, each update of a branch behind its base, and each re-run, stop and merge, with the time and the head commit. An entry that posted a chat message links to it, the way a search match does. A thread keeps its newest 200 entries.

| Why | The tab says |
|---|---|
| `not_agent_commit` | The head commit isn't one this thread's agent made, so it's left to you. |
| `auto_fix_off` | Sending failed checks to the agent is off for this thread. |
| `max_attempts` | Loop stopped sending fixes after N attempts. |
| `no_new_commit` | The last fix pushed no new commit. |
| `same_failure` | The same failure came back after a fix. |
| `infra_rerun` | The checks failed for runner reasons, so Loop re-ran them. |
| `infra_again` | The checks failed for runner reasons again after a re-run. |
| `fix_sent` | Loop sent the failure to the agent. |
| `conflict_sent` | Loop sent the conflict to the agent. |
| `fix_asked` | Fix it sent the failure to the agent. |
| `conflict_asked` | Fix it sent the conflict to the agent. |
| `alerted_elsewhere` | Another thread that shares this PR/MR shows the failure. |

Each message `loop-pr` sends carries a red `PR` badge in the chat.

## Merge when ready

Arming merge when ready uses the forge's own auto-merge when the repo allows it: `gh pr merge --auto` on GitHub, or GitLab's auto-merge (`merge_when_pipeline_succeeds` on older instances). Otherwise Loop merges itself. Once the checks pass and the PR/MR can merge cleanly, it merges once. Loop disarms its own merge when:

- someone other than the agent pushes a new head (with a notice in the thread);
- the PR/MR closes.

The method is the one `pr.merge_method` names when the repo allows it, else the first the repo allows: squash, then merge, then rebase.

Merging is owner-only. The routes aren't open to the agent's token, and no MCP tool merges.

## Configuration

```jsonc
"pr": {
  "events": {
    "checks_failed": {"enabled": true},
    "conflict": {"enabled": false, "prompt": "Rebase {{.Branch}} on {{.Base}} and force-push."},
    "comments": {"enabled": false, "prompt_path": "comments.md",  // ~/.loop/pr-events/comments.md
                 "authors": ["copilot-pull-request-reviewer[bot]"]},  // reviewers sent besides those with write access
    "behind": {"enabled": false}  // Loop updates the agent's branch when the base requires it up to date
  },
  "max_attempts": 3,     // failure and conflict prompts per PR/MR before they stop
  "merge_method": "",    // squash, merge or rebase; empty picks the first the repo allows
  "poll_sec": 30,        // how often a watched PR/MR is polled
  "idle_poll_sec": 300   // how often an open PR/MR is polled otherwise
}
```

The block can be set globally and per project. A project's `pr` block waits for your [trust](configuration.md#project-config-trust), since an event starts agent runs on its own. A project's event switch, `prompt`, `prompt_path` or `comments.authors` replaces the global one, and its `prompt_path` is looked up in the project's `.loop/pr-events/`, then in `~/.loop/pr-events/`. A `pr.auto_fix` from before events is moved to `pr.events.checks_failed.enabled` when Loop starts. See [Configuration — PR watching](configuration.md#pr-watching).
