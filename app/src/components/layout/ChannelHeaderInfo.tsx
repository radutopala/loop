import { useEffect, useState } from "react";
import { fetchCommits } from "../../api/git";
import { useChannelPR } from "../../hooks/useChannelPR";
import type { ColorPalette } from "../../theme";
import { fonts } from "../../theme";
import type { Channel } from "../../types";
import { logErr } from "../../utils/log";
import { openExternalUrl } from "../../utils/openExternal";
import { prKind, prRef, prState, prSummary } from "../../utils/prState";
import { ticketKey } from "../../utils/ticketUrl";
import { HoverTip } from "../chat/HoverTip";
import { RefreshIcon } from "../shared/RefreshIcon";

interface ChannelHeaderInfoProps {
  channel: Channel;
  colors: ColorPalette;
  /** When true, omit the branch display (e.g. when a HeaderBranchPicker is rendered separately). */
  hideBranch?: boolean;
}

/** Read-only channel info (dir path, ticket, PR, session, commit, branch) for use in header drag regions. */
export function ChannelHeaderInfo({ channel, colors, hideBranch }: ChannelHeaderInfoProps) {
  const dirPath = channel.dir_path || "";
  const branch = channel.branch || "";
  const commit = channel.commit || "";
  const ticketURL = channel.ticket_url?.trim() || "";
  const { pr, refreshing } = useChannelPR(channel.id, branch, channel.saved_pr);

  // For a worktree thread, flag when it still sits at its base branch's commit
  // (i.e. no commits made yet). Compare the worktree HEAD (channel.commit) to
  // the base branch's tip; the worktree shares the parent's .git so the base
  // ref is resolvable from its own dir.
  const [atBase, setAtBase] = useState(false);
  useEffect(() => {
    if (!channel.worktree || !channel.base_branch || !commit) {
      setAtBase(false);
      return;
    }
    let cancelled = false;
    fetchCommits(channel.id, channel.base_branch, 1)
      .then((commits) => {
        if (cancelled) return;
        const tip = commits[0];
        setAtBase(!!tip && (tip.short === commit || tip.hash.startsWith(commit)));
      })
      .catch(logErr("fetching base branch commit"));
    return () => {
      cancelled = true;
    };
  }, [channel.id, channel.worktree, channel.base_branch, commit]);

  if (!dirPath) return null;

  // One row that scrolls sideways when the window is too narrow, every
  // item kept whole.
  return (
    <span data-testid="header-info" style={{ display: "flex", alignItems: "center", flex: "0 1 auto", minWidth: 0, overflowX: "auto", scrollbarWidth: "none" }}>
      <HoverTip text={`Path\n${dirPath}\nDouble-click to copy`}>
        <span
          onDoubleClick={(e) => {
            navigator.clipboard.writeText(dirPath);
            const sel = window.getSelection();
            sel?.selectAllChildren(e.currentTarget);
          }}
          style={{
            fontSize: 12,
            color: colors.textDim,
            whiteSpace: "nowrap",
            flexShrink: 0,
            marginLeft: 12,
            cursor: "default",
            WebkitAppRegion: "no-drag",
          }}
        >
          {channel.display_path || dirPath}
        </span>
      </HoverTip>
      <span style={{ color: colors.border, flexShrink: 0, margin: "0 8px 0 12px" }}>|</span>
      <span style={{ fontSize: 11, color: colors.textDim, fontFamily: fonts.mono, flexShrink: 0, display: "inline-flex", alignItems: "center", gap: 4 }}>
        {channel.parent_id ? (
          <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round" aria-label="Thread">
            <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
          </svg>
        ) : (
          <span aria-label="Channel">#</span>
        )}
        <HoverTip text={`${channel.parent_id ? "Thread" : "Channel"}\n${channel.id}\nDouble-click to copy`}>
          <span
            onDoubleClick={(e) => {
              navigator.clipboard.writeText(channel.id);
              const sel = window.getSelection();
              sel?.selectAllChildren(e.currentTarget);
            }}
            style={{ cursor: "default", WebkitAppRegion: "no-drag" }}
          >
            {channel.id}
          </span>
        </HoverTip>
      </span>
      {ticketURL && (
        <>
          <span style={{ color: colors.border, flexShrink: 0, margin: "0 8px 0 12px" }}>|</span>
          <HoverTip text={`Ticket\n${ticketURL}\nClick to open`}>
            <span
              data-testid="header-ticket"
              role="link"
              onClick={() => openExternalUrl(ticketURL)}
              style={{
                fontSize: 11,
                color: colors.active,
                fontFamily: fonts.mono,
                flexShrink: 0,
                display: "inline-flex",
                alignItems: "center",
                gap: 4,
                cursor: "pointer",
                WebkitAppRegion: "no-drag",
              }}
            >
              <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round" aria-label="Ticket">
                <path d="M2 9a3 3 0 0 0 0 6v2a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-2a3 3 0 0 0 0-6V7a2 2 0 0 0-2-2H4a2 2 0 0 0-2 2z" />
                <path d="M13 5v2M13 17v2M13 11v2" />
              </svg>
              {ticketKey(ticketURL)}
            </span>
          </HoverTip>
        </>
      )}
      {pr && (
        <>
          <span style={{ color: colors.border, flexShrink: 0, margin: "0 8px 0 12px" }}>|</span>
          <HoverTip text={`${prKind(pr)} ${prSummary(pr)}\n${pr.url}\nClick to open`}>
            <span
              data-testid="header-pr"
              role="link"
              onClick={() => openExternalUrl(pr.url)}
              style={{
                fontSize: 11,
                color: colors.active,
                fontFamily: fonts.mono,
                flexShrink: 0,
                display: "inline-flex",
                alignItems: "center",
                gap: 4,
                cursor: "pointer",
                WebkitAppRegion: "no-drag",
              }}
            >
              <span data-testid="header-pr-state" data-state={prState(pr, "").label} style={{ width: 6, height: 6, borderRadius: 3, background: prState(pr, colors.textDim).dot, flexShrink: 0 }} />
              {prKind(pr)} {prRef(pr)}
            </span>
          </HoverTip>
          {refreshing && (
            <HoverTip text={`Refreshing\nShowing the ${prKind(pr)} as last looked up while it's looked up again.`}>
              <RefreshIcon testId="header-pr-refreshing" color={colors.textDim} style={{ marginLeft: 6, WebkitAppRegion: "no-drag" }} />
            </HoverTip>
          )}
        </>
      )}
      <>
        <span style={{ color: colors.border, flexShrink: 0, margin: "0 8px 0 12px" }}>|</span>
        <span style={{ fontSize: 11, color: colors.textDim, fontFamily: fonts.mono, flexShrink: 0, display: "inline-flex", alignItems: "center", gap: 4 }}>
          <svg width="10" height="10" viewBox="0 0 24 24" fill="currentColor" aria-label="Claude">
            <rect x="6" y="3" width="12" height="6" rx="3" />
            <rect x="2" y="10" width="20" height="6" rx="3" />
            <rect x="6" y="18" width="3" height="3" rx="0.5" />
            <rect x="15" y="18" width="3" height="3" rx="0.5" />
          </svg>
          {channel.session_id ? (
            <HoverTip text={`Session\n${channel.session_id}\nDouble-click to copy`}>
              <span
                onDoubleClick={(e) => {
                  navigator.clipboard.writeText(channel.session_id);
                  const sel = window.getSelection();
                  sel?.selectAllChildren(e.currentTarget);
                }}
                style={{ cursor: "default", WebkitAppRegion: "no-drag" }}
              >
                {channel.session_id}
              </span>
            </HoverTip>
          ) : (
            <span>no session</span>
          )}
        </span>
      </>
      {commit && (
        <>
          <span style={{ color: colors.border, flexShrink: 0, margin: "0 8px 0 12px" }}>|</span>
          <span style={{ fontSize: 11, color: colors.textDim, fontFamily: fonts.mono, flexShrink: 0, display: "inline-flex", alignItems: "center", gap: 4 }}>
            <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" strokeLinejoin="round" aria-label="Commit">
              <circle cx="12" cy="12" r="3" />
              <line x1="3" y1="12" x2="9" y2="12" />
              <line x1="15" y1="12" x2="21" y2="12" />
            </svg>
            <HoverTip text={`Commit\n${commit}\nDouble-click to copy`}>
              <span
                onDoubleClick={(e) => {
                  navigator.clipboard.writeText(commit);
                  const sel = window.getSelection();
                  sel?.selectAllChildren(e.currentTarget);
                }}
                style={{ cursor: "default", WebkitAppRegion: "no-drag" }}
              >
                {commit}
              </span>
            </HoverTip>
          </span>
        </>
      )}
      {branch && !hideBranch && (
        <>
          <span style={{ color: colors.border, flexShrink: 0, margin: "0 8px" }}>|</span>
          <HoverTip text={`Branch\n${branch}\nDouble-click to copy`}>
            <span
              onDoubleClick={(e) => {
                navigator.clipboard.writeText(branch);
                const sel = window.getSelection();
                sel?.selectAllChildren(e.currentTarget);
              }}
              style={{ fontSize: 11, color: channel.worktree ? colors.active : colors.textDim, fontFamily: fonts.mono, flexShrink: 0, cursor: "default", WebkitAppRegion: "no-drag" }}
            >
              <svg
                width="10"
                height="10"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="2.5"
                strokeLinecap="round"
                strokeLinejoin="round"
                style={{ marginRight: 2, verticalAlign: -1 }}
              >
                <line x1="6" y1="3" x2="6" y2="15" />
                <circle cx="18" cy="6" r="3" />
                <circle cx="6" cy="18" r="3" />
                <path d="M18 9a9 9 0 0 1-9 9" />
              </svg>
              {branch}
            </span>
          </HoverTip>
        </>
      )}
      {atBase && (
        <HoverTip text={`No commits yet\nThis worktree is still at the same commit as its base branch "${channel.base_branch}".`}>
          <span
            style={{
              fontSize: 10,
              color: colors.warning,
              fontFamily: fonts.mono,
              flexShrink: 0,
              marginLeft: 8,
              padding: "1px 6px",
              border: `1px solid ${colors.warning}`,
              borderRadius: 4,
              opacity: 0.85,
              WebkitAppRegion: "no-drag",
            }}
          >
            = {channel.base_branch}
          </span>
        </HoverTip>
      )}
    </span>
  );
}
