import { useEffect, useState } from "react";
import { fetchPR, type PRInfo } from "../api/git";
import { getPRStatus, type PRStatus } from "../api/pr";

/** A channel's PR as the app shows it. */
export interface ChannelPR {
  /** The PR on the branch; null without one. */
  pr: PRInfo | null;
  /** Whether pr is the saved lookup while a new one runs. */
  refreshing: boolean;
}

/** A lookup's outcome for key: its PR, null without one, undefined when it failed. */
interface Lookup {
  key: string;
  pr?: PRInfo | null;
}

const NO_LOOKUP: Lookup = { key: "" };

/**
 * The PR open on a channel's branch, looked up while enabled and again when
 * the branch changes. saved, the PR the channel list carries from the last
 * lookup, shows from the first render, marked refreshing, until the new one
 * lands; a failed lookup keeps it. The daemon caches lookups, so several
 * views asking for the same channel cost one `gh` call. With delayMs, it
 * looks up only once enabled has held that long.
 */
export function useChannelPR(channelId: string, branch: string | undefined, saved?: PRInfo, enabled = true, delayMs = 0): ChannelPR {
  const key = enabled && channelId && branch ? `${channelId}\n${branch}` : "";
  const [lookup, setLookup] = useState<Lookup>(NO_LOOKUP);
  useEffect(() => {
    setLookup(NO_LOOKUP);
    if (!key) return;
    let cancelled = false;
    const run = () =>
      fetchPR(channelId)
        .then((res) => {
          if (!cancelled) setLookup({ key, pr: res.present && res.pr ? res.pr : null });
        })
        .catch(() => {
          if (!cancelled) setLookup({ key });
        });
    const timer = delayMs > 0 ? setTimeout(run, delayMs) : undefined;
    if (!timer) void run();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [key, channelId, delayMs]);
  const done = key !== "" && lookup.key === key;
  if (done && lookup.pr !== undefined) return { pr: lookup.pr, refreshing: false };
  const pr = branch ? (saved ?? null) : null;
  return { pr, refreshing: !!pr && key !== "" && !done };
}

/**
 * The watcher's status of a channel's PR/MR, looked up while enabled; null
 * without one or when the lookup fails.
 */
export function useChannelPRStatus(channelId: string, enabled: boolean): PRStatus | null {
  const [status, setStatus] = useState<PRStatus | null>(null);
  useEffect(() => {
    if (!enabled || !channelId) {
      setStatus(null);
      return;
    }
    let cancelled = false;
    getPRStatus(channelId)
      .then((res) => {
        if (!cancelled) setStatus(res);
      })
      .catch(() => {
        if (!cancelled) setStatus(null);
      });
    return () => {
      cancelled = true;
    };
  }, [channelId, enabled]);
  return status;
}
