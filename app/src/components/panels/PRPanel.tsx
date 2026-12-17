import { useEffect, useState } from "react";
import { cancelMerge, fixPR, getPRCheckLog, getPRHistory, mergePR, PR_EVENTS, type PRFailedCheck, type PRLogEntry, type PRStatus, rerunPRChecks, setPREvent } from "../../api/pr";
import type { ColorPalette } from "../../theme";
import { fonts } from "../../theme";
import { inAppHref, messageLink } from "../../utils/messageLinks";
import {
  type PRTone,
  prCanFix,
  prCanRerun,
  prCheckText,
  prChip,
  prConflictText,
  prEventHint,
  prEventLabel,
  prEventSwitch,
  prEventToggle,
  prLabel,
  prLogKindLabel,
  prMergeActions,
  prMergeMethod,
  prReasonText,
  prStaleCheckout,
} from "../../utils/prStatus";
import { HoverTip } from "../chat/HoverTip";

export function prToneColor(tone: PRTone, colors: ColorPalette): string {
  switch (tone) {
    case "ok":
      return "#3fb950";
    case "failed":
      return colors.error;
    case "running":
      return colors.warning;
    case "merging":
      return colors.active;
    case "merged":
      return "#a371f7";
    default:
      return colors.textDim;
  }
}

function openLink(e: React.MouseEvent, url?: string) {
  e.preventDefault();
  if (url) window.open(url, "_blank", "noopener,noreferrer");
}

const historyTime = (at: string) => new Date(at).toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });

/**
 * What Loop did on the PR/MR, newest first: each entry that posted a chat
 * message links to it, as a search match does. It refetches when the
 * watcher reports a new entry (log_id), and shows nothing while empty.
 */
function PRHistory({ channelId, number, logId, colors, heading }: { channelId: string; number: number; logId?: number; colors: ColorPalette; heading: React.CSSProperties }) {
  const [entries, setEntries] = useState<PRLogEntry[]>([]);
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    getPRHistory(channelId, number)
      .then((es) => {
        if (!current) return;
        setEntries(es);
        setError("");
      })
      .catch((err: unknown) => {
        if (current) setError(err instanceof Error ? err.message : String(err));
      });
    return () => {
      current = false;
    };
  }, [channelId, number, logId]);
  if (!entries.length && !error) return null;
  return (
    <div data-testid="git-panel-pr-history" style={{ display: "flex", flexDirection: "column", gap: 4 }}>
      <span style={heading}>History</span>
      {error && <span style={{ color: colors.error, fontSize: 11 }}>{error}</span>}
      {entries.map((e) => {
        const href = e.message_id ? inAppHref(messageLink(channelId, e.message_id)) : null;
        return (
          <div key={e.id} data-testid="git-panel-pr-history-entry" style={{ display: "flex", alignItems: "baseline", gap: 6, fontSize: 11 }}>
            <span style={{ color: colors.textDim, whiteSpace: "nowrap" }}>{historyTime(e.created_at)}</span>
            <span style={{ color: colors.textLight, whiteSpace: "nowrap" }}>{prLogKindLabel(e.kind)}</span>
            {e.head_sha && <span style={{ fontFamily: fonts.mono, color: colors.textDim }}>{e.head_sha.slice(0, 7)}</span>}
            {href ? (
              <a href={href} data-testid="git-panel-pr-history-link" style={{ color: colors.active, textDecoration: "none", minWidth: 0 }}>
                {e.text}
              </a>
            ) : (
              <span style={{ color: colors.text, minWidth: 0 }}>{e.text}</span>
            )}
          </div>
        );
      })}
    </div>
  );
}

/** A failed check's log as the panel holds it: loading, its tail, or why not. */
type LogView = { loading: true } | { loading: false; text: string; error?: boolean };

/**
 * The Git panel's PR/MR tab for the thread's PR/MR: its checks, why the
 * watcher did what it did, the failed checks linking to the forge with their
 * logs on demand, a toggle per PR event, "Fix it", "Re-run failed", and the
 * merge buttons, then the PR history. onChanged refetches the status after an action.
 */
export function PRPanel({ channelId, status, colors, onChanged }: { channelId: string; status: PRStatus; colors: ColorPalette; onChanged: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [logs, setLogs] = useState<Record<string, LogView>>({});
  const chip = prChip(status);
  const merge = prMergeActions(status);
  const method = prMergeMethod(status);
  const conflict = prConflictText(status);
  const reason = prReasonText(status);
  const failed = status.failed ?? [];
  // The check times count down to the next check.
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!status.checked_at) return;
    const id = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(id);
  }, [status.checked_at]);
  const checkText = prCheckText(status, now);
  const run = (action: () => Promise<void>) => {
    setBusy(true);
    setError("");
    action()
      .then(onChanged)
      .catch((err: unknown) => setError(err instanceof Error ? err.message : String(err)))
      .finally(() => setBusy(false));
  };
  const toggleLog = (f: PRFailedCheck) => {
    if (logs[f.id]) {
      setLogs(({ [f.id]: _, ...rest }) => rest);
      return;
    }
    setLogs((l) => ({ ...l, [f.id]: { loading: true } }));
    getPRCheckLog(channelId, f.id)
      .then((text) => setLogs((l) => ({ ...l, [f.id]: { loading: false, text: text || "(empty log)" } })))
      .catch((err: unknown) => setLogs((l) => ({ ...l, [f.id]: { loading: false, text: err instanceof Error ? err.message : String(err), error: true } })));
  };
  const btn: React.CSSProperties = {
    background: "none",
    border: `1px solid ${colors.border}`,
    borderRadius: 4,
    color: colors.textLight,
    cursor: busy ? "default" : "pointer",
    fontSize: 11,
    padding: "2px 8px",
    opacity: busy ? 0.6 : 1,
  };
  const heading: React.CSSProperties = { fontSize: 10, fontWeight: 700, textTransform: "uppercase", letterSpacing: 1, color: colors.textDim };
  const sha = (s: string) => <span style={{ fontFamily: fonts.mono, color: colors.textLight }}>{s.slice(0, 7)}</span>;
  const withMethod = (label: string) => (method ? `${label} (${method})` : label);
  const open = !status.merged && !status.closed;
  const { total, passed, failed: nFailed, pending } = status.checks;
  return (
    <div data-testid="git-panel-pr" style={{ flex: 1, overflowY: "auto", display: "flex", flexDirection: "column", gap: 12, padding: "10px 12px", fontSize: 12, color: colors.text }}>
      <div style={{ display: "flex", flexDirection: "column", gap: 4 }}>
        <a
          href={status.url}
          onClick={(e) => openLink(e, status.url)}
          data-testid="git-panel-pr-chip"
          data-tone={chip.tone}
          style={{ color: prToneColor(chip.tone, colors), fontFamily: fonts.mono, textDecoration: "none", fontSize: 13 }}
        >
          {prLabel(status)} · {chip.text}
        </a>
        {total > 0 && (
          <span style={{ color: colors.textDim, fontSize: 11 }}>
            {passed}/{total} passed{nFailed > 0 && ` · ${nFailed} failed`}
            {pending > 0 && ` · ${pending} running`}
            {total - passed - nFailed - pending > 0 && ` · ${total - passed - nFailed - pending} skipped`}
          </span>
        )}
        {status.head_sha && <span style={{ color: colors.textDim, fontSize: 11 }}>head {sha(status.head_sha)}</span>}
        {checkText && (
          <span data-testid="git-panel-pr-checks-at" style={{ color: colors.textDim, fontSize: 11 }}>
            {checkText}
          </span>
        )}
        {!!status.unresolved_threads && (
          <a href={status.url} onClick={(e) => openLink(e, status.url)} data-testid="git-panel-pr-threads" style={{ color: colors.warning, fontSize: 11, textDecoration: "none" }}>
            {status.unresolved_threads} unresolved review thread{status.unresolved_threads > 1 ? "s" : ""}
          </a>
        )}
        {prStaleCheckout(status) && (
          <span data-testid="git-panel-pr-stale" style={{ color: colors.warning, fontSize: 11 }}>
            The checkout is at {sha(status.checkout_sha!)}
            {status.checkout_updated
              ? `, behind the head: Loop updated the branch with the latest ${status.base_ref || "base"}, and pulls the update in once the agent is idle, or says in the chat why it can't.`
              : ", not the head: it was pushed from elsewhere, or the checkout has commits not pushed yet."}
          </span>
        )}
        {conflict && (
          <span data-testid="git-panel-pr-conflict" style={{ color: colors.error, fontSize: 11 }}>
            {conflict}
          </span>
        )}
        {reason && (
          <span data-testid="git-panel-pr-reason" style={{ color: colors.textLight, fontSize: 11 }}>
            {reason}
          </span>
        )}
        {status.attempts > 0 && (
          <span style={{ color: colors.textDim, fontSize: 11 }}>
            Fix attempts: {status.attempts}/{status.max_attempts}
          </span>
        )}
      </div>

      {open && (
        <div style={{ display: "flex", alignItems: "center", gap: 6, flexWrap: "wrap" }}>
          {PR_EVENTS.map((ev) => (
            <HoverTip key={ev} text={prEventHint(ev)}>
              <label data-testid={`git-panel-pr-event-${ev}`} style={{ display: "inline-flex", alignItems: "center", gap: 4, color: colors.textDim, cursor: "pointer", fontSize: 11, marginRight: 4 }}>
                <input type="checkbox" checked={prEventSwitch(status, ev).enabled} disabled={busy} onChange={() => run(() => setPREvent(channelId, ev, prEventToggle(status, ev)))} />
                {prEventLabel(status, ev)}
              </label>
            </HoverTip>
          ))}
          {prCanFix(status) && (
            <button
              style={btn}
              disabled={busy}
              onClick={() => run(() => fixPR(channelId))}
              title={status.merge_state === "conflict" ? "Send the merge conflict to the agent now" : "Send the failure to the agent now"}
            >
              Fix it
            </button>
          )}
          {prCanRerun(status) && (
            <button style={btn} disabled={busy} onClick={() => run(() => rerunPRChecks(channelId))} title="Re-run the failed checks on the forge">
              Re-run failed
            </button>
          )}
          {merge.whenReady && (
            <button style={btn} disabled={busy} onClick={() => run(() => mergePR(channelId, true))} title="Merge once the checks pass">
              {withMethod("Merge when ready")}
            </button>
          )}
          {merge.cancel && (
            <button style={btn} disabled={busy} onClick={() => run(() => cancelMerge(channelId))}>
              {withMethod("Cancel auto-merge")}
            </button>
          )}
          {merge.now && (
            <button style={btn} disabled={busy} onClick={() => run(() => mergePR(channelId, false))}>
              {withMethod("Merge now")}
            </button>
          )}
        </div>
      )}
      {error && <span style={{ color: colors.error, fontSize: 11 }}>{error}</span>}

      {failed.length > 0 && (
        <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
          <span style={heading}>Failed checks</span>
          {failed.map((f) => {
            const log = logs[f.id];
            return (
              <div key={f.id} style={{ display: "flex", flexDirection: "column", gap: 4 }}>
                <div style={{ display: "flex", alignItems: "center", gap: 6 }}>
                  <span style={{ color: colors.error }}>✗</span>
                  <a
                    href={f.url}
                    onClick={(e) => openLink(e, f.url)}
                    style={{ color: colors.textLight, textDecoration: "none", fontFamily: fonts.mono, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}
                  >
                    {f.group ? `${f.group} / ${f.name}` : f.name}
                  </a>
                  {f.infra && <span style={{ color: colors.textDim }}>(runner)</span>}
                  <div style={{ flex: 1 }} />
                  <button data-testid="git-panel-pr-log-toggle" style={{ ...btn, cursor: "pointer", opacity: 1, fontSize: 10, padding: "1px 6px" }} onClick={() => toggleLog(f)}>
                    {log ? "Hide log" : "Log"}
                  </button>
                </div>
                {log && (
                  <pre
                    data-testid="git-panel-pr-log"
                    style={{
                      margin: 0,
                      padding: 8,
                      maxHeight: 320,
                      overflow: "auto",
                      backgroundColor: colors.bg,
                      border: `1px solid ${colors.border}`,
                      borderRadius: 4,
                      fontFamily: fonts.mono,
                      fontSize: 10,
                      lineHeight: 1.4,
                      whiteSpace: "pre-wrap",
                      wordBreak: "break-all",
                      color: !log.loading && log.error ? colors.error : colors.textLight,
                    }}
                  >
                    {log.loading ? "Loading…" : log.text}
                  </pre>
                )}
              </div>
            );
          })}
        </div>
      )}

      <PRHistory channelId={channelId} number={status.number} logId={status.log_id} colors={colors} heading={heading} />
    </div>
  );
}
