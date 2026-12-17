import type { PREvent, PREventSwitch, PRLogKind, PRStatus } from "../api/pr";

/** The author of the messages the PR watcher sends the agent. */
export const PR_AUTHOR_ID = "loop-pr";

/** How the PR/MR chip reads: its color follows the tone. */
export type PRTone = "ok" | "failed" | "running" | "merging" | "merged" | "closed";

/** "PR #342" or, for a GitLab merge request, "MR !57". */
export function prLabel(d: Pick<PRStatus, "kind" | "number">): string {
  return d.kind === "mr" ? `MR !${d.number}` : `PR #${d.number}`;
}

/**
 * The PR/MR chip: merged or closed once the PR/MR is, else a merge conflict
 * with its base, its failures, then the checks still running, an armed
 * merge, and finally the checks passing.
 */
export function prChip(d: PRStatus): { text: string; tone: PRTone } {
  if (d.merged) return { text: "merged", tone: "merged" };
  if (d.closed) return { text: "closed", tone: "closed" };
  if (d.merge_state === "conflict") return { text: "⚠ conflicts", tone: "failed" };
  const { total, failed, pending } = d.checks;
  if (failed > 0) return { text: `✗ ${failed} failing`, tone: "failed" };
  if (pending > 0) return { text: `◌ ${total - pending}/${total} running`, tone: "running" };
  if (d.merge_armed || d.auto_merge) return { text: "merging when ready", tone: "merging" };
  return { text: total > 0 ? "✓ checks" : "no checks", tone: "ok" };
}

/**
 * The merge buttons a PR/MR offers: none once it's merged or closed. Only a
 * merge Loop armed can be cancelled here; an auto-merge turned on outside
 * Loop offers neither arming nor cancelling.
 */
export function prMergeActions(d: PRStatus): { whenReady: boolean; cancel: boolean; now: boolean } {
  if (d.merged || d.closed) return { whenReady: false, cancel: false, now: false };
  const armed = !!d.merge_armed;
  const green = d.checks.failed === 0 && d.checks.pending === 0;
  return { whenReady: !armed && !d.auto_merge, cancel: armed, now: green && d.merge_state === "clean" };
}

/** The merge method shown: the armed one, else the one a merge would use. */
export function prMergeMethod(d: PRStatus): string {
  return d.merge_armed || d.merge_method || "";
}

/**
 * The Git panel's PR/MR tab badge: the chip's state in a few characters, so the
 * tab reads it from any other tab.
 */
export function prTabBadge(d: PRStatus): { text: string; tone: PRTone } {
  const chip = prChip(d);
  const { total, failed, pending } = d.checks;
  switch (chip.tone) {
    case "failed":
      return { text: d.merge_state === "conflict" ? "⚠" : `✗ ${failed}`, tone: chip.tone };
    case "running":
      return { text: `◌ ${total - pending}/${total}`, tone: chip.tone };
    case "merged":
    case "closed":
      return chip;
    default:
      return { text: total > 0 ? "✓" : "", tone: chip.tone };
  }
}

/** The merge conflict an open PR/MR has with its base, in a sentence; empty without one. */
export function prConflictText(d: PRStatus): string {
  if (d.merged || d.closed || d.merge_state !== "conflict") return "";
  return `Merge conflicts with ${d.base_ref || "its base"}.`;
}

/** Why the watcher last acted as it did on a failure, in a sentence. */
export function prReasonText(d: PRStatus): string {
  switch (d.reason) {
    case "not_agent_commit":
      return "The head commit isn't one this thread's agent made, so it's left to you.";
    case "auto_fix_off":
      return "Sending failed checks to the agent is off for this thread.";
    case "max_attempts":
      return `Loop stopped sending fixes after ${d.attempts} attempts.`;
    case "no_new_commit":
      return "The last fix pushed no new commit.";
    case "same_failure":
      return "The same failure came back after a fix.";
    case "infra_rerun":
      return "The checks failed for runner reasons, so Loop re-ran them.";
    case "infra_again":
      return "The checks failed for runner reasons again after a re-run.";
    case "fix_sent":
      return "Loop sent the failure to the agent.";
    case "conflict_sent":
      return "Loop sent the conflict to the agent.";
    case "fix_asked":
      return "Fix it sent the failure to the agent.";
    case "conflict_asked":
      return "Fix it sent the conflict to the agent.";
    case "alerted_elsewhere":
      return "Another thread that shares this PR/MR shows the failure.";
    default:
      return "";
  }
}

/** A span of ms as "45s", "4m 48s", "2h 5m" or "3d". */
function span(ms: number): string {
  const secs = Math.max(0, Math.round(ms / 1000));
  if (secs < 60) return `${secs}s`;
  const mins = Math.floor(secs / 60);
  if (mins < 60) return secs % 60 ? `${mins}m ${secs % 60}s` : `${mins}m`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return mins % 60 ? `${hours}h ${mins % 60}m` : `${hours}h`;
  return `${Math.floor(hours / 24)}d`;
}

/**
 * When the watcher last checked the PR/MR and checks it next, as of now:
 * the PR events fire on a check. Empty before a check is told.
 */
export function prCheckText(d: PRStatus, now: number): string {
  if (!d.checked_at) return "";
  const checked = `Checked ${span(now - d.checked_at)} ago`;
  if (d.merged || d.closed) return checked;
  if (!d.next_check_at) return `${checked} · no check scheduled: the next commit, agent run or PR lookup starts one`;
  const left = d.next_check_at - now;
  return `${checked} · ${left > 0 ? `next check in ${span(left)}` : "checking now"}`;
}

/** Whether the thread's checkout is at another commit than the PR/MR's head. */
export function prStaleCheckout(d: PRStatus): boolean {
  return !!d.checkout_sha && !!d.head_sha && d.checkout_sha !== d.head_sha;
}

/** Whether "Re-run failed" has failed checks to re-run. */
export function prCanRerun(d: PRStatus): boolean {
  return !d.merged && !d.closed && d.checks.failed > 0;
}

/** Whether "Fix it" has a failure to send; a merge conflict is yours to resolve. */
export function prCanFix(d: PRStatus): boolean {
  return !d.merged && !d.closed && (d.checks.failed > 0 || d.merge_state === "conflict") && d.pr_attention !== "fixing";
}

const prEventNames: Record<PREvent, string> = {
  checks_failed: "Send failed checks",
  conflict: "Send conflicts",
  comments: "Send review comments",
  behind: "Update behind branch",
};

const prEventHints: Record<PREvent, string> = {
  checks_failed: "Send failed checks\nWhen the checks fail on the agent's own commit, send the failures with their logs to the agent to fix.",
  conflict: "Send conflicts\nWhen the PR/MR conflicts with its base on the agent's own commit, ask the agent to merge the base and resolve it.",
  comments: "Send review comments\nSend new review comments from people who can push, and from the config's listed authors, to the agent, once a review is done.",
  behind:
    "Update behind branch\nWhen the base requires the PR/MR up to date and the agent's own commit is behind it, Loop updates it as the Update branch (GitHub) or Rebase (GitLab) button does; the agent gets no prompt.",
};

const prLogKindNames: Record<PRLogKind, string> = {
  checks_failed: "failed checks",
  conflict: "conflict",
  comments: "review comments",
  behind: "update",
  rerun: "re-run",
  stopped: "stopped",
  merge: "merge",
};

/** A PR history entry's kind, as the PR/MR tab labels it; an unknown one as it is. */
export function prLogKindLabel(kind: string): string {
  return prLogKindNames[kind as PRLogKind] ?? kind;
}

/** A PR event's switch: the thread's, or off before the watcher has told it. */
export function prEventSwitch(d: PRStatus, ev: PREvent): PREventSwitch {
  return d.events?.[ev] ?? { enabled: false, default: false };
}

/** A PR event toggle's label: the effective setting, and the config's when the thread overrides it. */
export function prEventLabel(d: PRStatus, ev: PREvent): string {
  const on = (v: boolean) => (v ? "on" : "off");
  const sw = prEventSwitch(d, ev);
  const label = `${prEventNames[ev]}: ${on(sw.enabled)}`;
  return sw.enabled === sw.default ? label : `${label} (default ${on(sw.default)})`;
}

/** What a PR event's toggle does, for its hover. */
export function prEventHint(ev: PREvent): string {
  return prEventHints[ev];
}

/**
 * The override that flips a PR event's toggle: back to the config's (null)
 * when that's what flipping gives, else the flipped value.
 */
export function prEventToggle(d: PRStatus, ev: PREvent): boolean | null {
  const sw = prEventSwitch(d, ev);
  const next = !sw.enabled;
  return next === sw.default ? null : next;
}

/** Whether a chat message is one the PR watcher sent the agent. */
export function isPRMessage(m: { author_id: string; is_bot: boolean }): boolean {
  return !m.is_bot && m.author_id === PR_AUTHOR_ID;
}
