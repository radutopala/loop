import { useCallback, useEffect, useRef, useState } from "react";
import { fetchRoots, type RootEntry } from "../../api/files";
import type { CommitEntry, DiffResponse, PRInfo } from "../../api/loopApi";
import { fetchBranches, fetchCommits, fetchDiff, fetchPR } from "../../api/loopApi";
import { getPRStatus, type PRStatus } from "../../api/pr";
import { useEventStream } from "../../hooks/useEventStream";
import { useTheme } from "../../ThemeContext";
import type { ColorPalette } from "../../theme";
import { fonts } from "../../theme";
import type { AgentStatusData, WSEvent } from "../../types";
import { tildePath } from "../../utils/homePath";
import { logErr } from "../../utils/log";
import { prKind, prRef, prState, prSummary } from "../../utils/prState";
import { prTabBadge } from "../../utils/prStatus";
import { storageGet, storageSet } from "../../utils/storage";
import type { FileLinkOpenDetail } from "../chat/FileLink";
import { ContextMenu } from "../shared/ContextMenu";
import { BranchesPanel } from "./BranchesPanel";
import { CommitDiffView } from "./CommitDiffView";
import { CommitHistory } from "./CommitHistory";
import type { ParsedFile } from "./DiffViewer";
import { DiffViewer, fileKey } from "./DiffViewer";
import { COMMITS_PAGE, type GitMode, type GitView, gitViewKey, loadGitView } from "./gitView";
import { PaneRootSelect } from "./PaneRootSelect";
import { PRPanel, prToneColor } from "./PRPanel";
import { loadPaneRoot, savePaneRoot } from "./paneRoot";
import { RootPicker } from "./RootPicker";
import { WorktreesPanel } from "./WorktreesPanel";

const MIN_WIDTH = 280;
const MAX_WIDTH_PERCENT = 0.6;
const POLL_INTERVAL = 5_000;
const WIDTH_STORAGE_KEY = "loop-diff-panel-width";

function loadWidth(): number {
  const stored = storageGet(WIDTH_STORAGE_KEY);
  if (stored) {
    const w = parseInt(stored, 10);
    if (w >= MIN_WIDTH) return w;
  }
  // Default to max width on first open
  return Math.floor(window.innerWidth * MAX_WIDTH_PERCENT);
}

function saveWidth(w: number) {
  storageSet(WIDTH_STORAGE_KEY, String(w));
}

interface GitPanelProps {
  channelId: string | null;
  dirPath?: string;
  /** The daemon user's home, which copied paths show as ~. */
  homeDir?: string;
  branch?: string;
  maximized?: boolean;
  sidebarOpen?: boolean;
  tabBar?: React.ReactNode;
  embedded?: boolean;
  /** Pane leaf id. When set, the root selector moves into the pane header. */
  leafId?: string;
  isWorktree?: boolean;
  hasBranch?: boolean;
  onToggleSidebar?: () => void;
  onOpenPalette?: () => void;
  onToggleMaximize?: () => void;
  onImportWorktree?: (channelId: string, worktreePath: string) => Promise<void>;
  onSelectThread?: (threadId: string) => void;
  onStatusChange?: () => void;
  onClose: () => void;
}

function buildHeaderBtnStyle(colors: ColorPalette): React.CSSProperties {
  return {
    background: "none",
    border: "none",
    color: colors.textDim,
    cursor: "pointer",
    padding: 4,
    lineHeight: 1,
    borderRadius: 4,
    display: "flex",
    alignItems: "center",
  };
}

export function GitPanel({
  channelId,
  dirPath,
  homeDir,
  branch,
  maximized,
  sidebarOpen,
  tabBar,
  embedded,
  leafId,
  isWorktree,
  hasBranch,
  onToggleSidebar,
  onOpenPalette,
  onToggleMaximize,
  onImportWorktree,
  onSelectThread,
  onStatusChange,
  onClose,
}: GitPanelProps) {
  const { colors, fontSizes } = useTheme();
  const [width, setWidth] = useState(loadWidth);
  const [resizing, setResizing] = useState(false);
  const [data, setData] = useState<DiffResponse | null>(null);
  const [parsedFiles, setParsedFiles] = useState<ParsedFile[]>([]);
  const [expandedFiles, setExpandedFiles] = useState<Set<string>>(new Set());
  const [loading, setLoading] = useState(false);
  const [fileContextMenu, setFileContextMenu] = useState<{ x: number; y: number; path: string } | null>(null);
  // Mode state
  const [gitMode, setGitMode] = useState<GitMode>("uncommitted");
  const [branches, setBranches] = useState<string[]>([]);
  const [sourceBranch, setSourceBranch] = useState<string>("");
  const [targetBranch, setTargetBranch] = useState<string>("");
  const [commitBranch, setCommitBranch] = useState<string>("");
  const [commits, setCommits] = useState<CommitEntry[]>([]);
  const [commitsLoading, setCommitsLoading] = useState(false);
  const [commitsHasMore, setCommitsHasMore] = useState(true);
  // The commit whose diff replaces the list; null shows the list.
  const [selectedCommit, setSelectedCommit] = useState<CommitEntry | null>(null);
  const prevDiffRef = useRef<string>("");
  const [diffVersion, setDiffVersion] = useState(0);
  const panelRef = useRef<HTMLDivElement>(null);
  const [pr, setPR] = useState<PRInfo | null>(null);
  // The status of the channel's PR/MR, null without one (or without PR watching).
  const [prStatus, setPRStatus] = useState<PRStatus | null>(null);
  // Multi-root workspace support: primary dir_path + extra_dirs. When the
  // channel has no extras, roots.length is 1 and the dropdown is hidden.
  const [roots, setRoots] = useState<RootEntry[]>([]);
  // Kept per pane ("git" for the standalone panel), so the remount a channel
  // or view switch does keeps the selected root.
  const rootPaneId = leafId ?? "git";
  const [rootIndex, setRootIndexState] = useState(() => loadPaneRoot(channelId, rootPaneId));
  const setRootIndex = useCallback(
    (index: number) => {
      setRootIndexState(index);
      savePaneRoot(channelId, rootPaneId, index);
    },
    [channelId, rootPaneId],
  );
  // Track which channel's PR has seeded sourceBranch so a manual re-pick by
  // the user isn't clobbered when the same channel's PR refreshes.
  const prSeededRef = useRef<string>("");

  const headerBtnStyle = buildHeaderBtnStyle(colors);
  const hoverIn = (e: React.MouseEvent<HTMLButtonElement>) => {
    e.currentTarget.style.backgroundColor = colors.hoverBg;
    e.currentTarget.style.color = colors.textLight;
  };
  const hoverOut = (e: React.MouseEvent<HTMLButtonElement>) => {
    e.currentTarget.style.backgroundColor = "transparent";
    e.currentTarget.style.color = colors.textDim;
  };

  // The PR/MR tab's data; a daemon without PR watching answers with an error.
  const loadPRStatus = useCallback((id: string) => {
    getPRStatus(id)
      .then(setPRStatus)
      .catch(() => setPRStatus(null));
  }, []);

  // Load PR info. When a PR is open, seed sourceBranch to the PR's base
  // (only once per channel) so the Branches Diff mode defaults to the PR's
  // target rather than main. `fresh` bypasses the backend lookup cache —
  // used right after an agent run completes, when a new PR is most likely.
  const loadPR = useCallback(
    (fresh = false) => {
      if (!channelId) {
        setPR(null);
        setPRStatus(null);
        return;
      }
      fetchPR(channelId, fresh)
        .then((res) => {
          if (res.present && res.pr) {
            setPR(res.pr);
            loadPRStatus(channelId);
            if (prSeededRef.current !== channelId) {
              setSourceBranch(res.pr.base_ref);
              prSeededRef.current = channelId;
            }
          } else {
            setPR(null);
            setPRStatus(null);
          }
        })
        .catch(() => setPR(null));
    },
    [channelId],
  ); // eslint-disable-line react-hooks/exhaustive-deps

  // Fetch PR info on mount and when channel changes.
  useEffect(() => {
    loadPR();
  }, [loadPR]);

  // Fetch the channel's roots (primary dir_path + extra_dirs) so the diff can
  // be scoped to any of them via a dropdown. On a channel switch, take that
  // channel's kept root; one that's gone from the channel falls back to 0.
  useEffect(() => {
    setRootIndexState(loadPaneRoot(channelId, rootPaneId));
    if (!channelId) {
      setRoots([]);
      return;
    }
    let cancelled = false;
    fetchRoots(channelId)
      .then((r) => {
        if (cancelled) return;
        setRoots(r);
        if (loadPaneRoot(channelId, rootPaneId) >= r.length) setRootIndex(0);
      })
      .catch(() => {
        if (!cancelled) setRoots([]);
      });
    return () => {
      cancelled = true;
    };
  }, [channelId, rootPaneId, setRootIndex]);

  // Fetch branch list when switching to branch or commits mode. Re-runs when
  // `pr` or `rootIndex` changes so the dropdown reflects the active workspace
  // root's branches and worktrees, and so the PR's base ref is included as a
  // selectable option even if it isn't a local branch.
  useEffect(() => {
    if ((gitMode === "branches" || gitMode === "commits") && channelId) {
      fetchBranches(channelId, rootIndex)
        .then((info) => {
          // Combine regular branches + current branch (which may be filtered out of the list).
          const all = new Set(info.branches);
          if (info.current) all.add(info.current);
          // Also include worktree branches.
          for (const wt of info.worktrees ?? []) {
            if (wt.branch) all.add(wt.branch);
          }
          // The PR's base ref only applies to the primary root; extra_dirs may
          // be unrelated repos so don't pollute their dropdown with it.
          if (rootIndex === 0 && pr?.base_ref) all.add(pr.base_ref);
          const sorted = [...all].sort();
          setBranches(sorted);
          // Reset any selection that doesn't exist in the new root's branch
          // set — otherwise the dropdown points at a branch git can't resolve
          // and the commits / diff view comes back empty.
          const defaultSource = (() => {
            if (rootIndex === 0 && pr?.base_ref && sorted.includes(pr.base_ref)) return pr.base_ref;
            const main = sorted.find((b) => b === "main" || b === "master");
            return main ?? info.current ?? sorted[0] ?? "";
          })();
          setSourceBranch((prev) => (prev && all.has(prev) ? prev : defaultSource));
          setTargetBranch((prev) => (prev && all.has(prev) ? prev : (info.current ?? "")));
          setCommitBranch((prev) => (prev && all.has(prev) ? prev : (info.current ?? "")));
        })
        .catch(logErr("fetching branch info"));
    }
  }, [gitMode, channelId, pr?.base_ref, rootIndex]); // eslint-disable-line react-hooks/exhaustive-deps

  // An open commit belongs to the list it was picked from; leaving that list
  // (another branch, root, channel or tab) closes it.
  useEffect(() => {
    setSelectedCommit(null);
  }, [channelId, commitBranch, rootIndex, gitMode]);

  // Load first page of commits when branch changes. Re-runs on rootIndex so
  // switching workspace roots refetches commits for the new dir.
  useEffect(() => {
    if (gitMode !== "commits" || !channelId || !commitBranch) return;
    setCommitsLoading(true);
    setCommitsHasMore(true);
    fetchCommits(channelId, commitBranch, COMMITS_PAGE, 0, rootIndex)
      .then((c) => {
        setCommits(c);
        setCommitsHasMore(c.length >= COMMITS_PAGE);
      })
      .catch(() => {
        setCommits([]);
        setCommitsHasMore(false);
      })
      .finally(() => setCommitsLoading(false));
  }, [gitMode, channelId, commitBranch, rootIndex]); // eslint-disable-line react-hooks/exhaustive-deps

  const loadMoreCommits = useCallback(() => {
    if (!channelId || !commitBranch || commitsLoading || !commitsHasMore) return;
    setCommitsLoading(true);
    fetchCommits(channelId, commitBranch, COMMITS_PAGE, commits.length, rootIndex)
      .then((c) => {
        setCommits((prev) => [...prev, ...c]);
        setCommitsHasMore(c.length >= COMMITS_PAGE);
      })
      .catch(() => setCommitsHasMore(false))
      .finally(() => setCommitsLoading(false));
  }, [channelId, commitBranch, commitsLoading, commitsHasMore, commits.length, rootIndex]);

  // The view on screen; loadGitView drops an answer for one that's gone.
  const viewKey = channelId ? gitViewKey({ channelId, mode: gitMode, sourceBranch, targetBranch, commitBranch, rootIndex }) : "";
  const viewKeyRef = useRef(viewKey);
  viewKeyRef.current = viewKey;

  const load = useCallback(async () => {
    if (!channelId) return;
    const view: GitView = { channelId, mode: gitMode, sourceBranch, targetBranch, commitBranch, rootIndex };
    const key = gitViewKey(view);
    await loadGitView(view, { fetchCommits, fetchDiff }, () => viewKeyRef.current === key, {
      commitsStarted: () => {
        setCommitsLoading(true);
        setCommitsHasMore(true);
      },
      commits: (c, hasMore) => {
        setCommits(c);
        setCommitsHasMore(hasMore);
      },
      commitsDone: () => setCommitsLoading(false),
      diff: (d, files) => {
        // If diff changed, bump version to reset DiffViewer internal state
        if (d.diff !== prevDiffRef.current) {
          prevDiffRef.current = d.diff;
          setDiffVersion((v) => v + 1);
        }
        setData(d);
        setParsedFiles(files);
      },
      diffDone: () => setLoading(false),
    });
  }, [channelId, gitMode, sourceBranch, targetBranch, commitBranch, rootIndex]);

  // Initial load + background polling fallback
  useEffect(() => {
    setLoading(true);
    setData(null);
    setParsedFiles([]);
    setExpandedFiles(new Set());
    load();
    const id = setInterval(load, POLL_INTERVAL);
    return () => clearInterval(id);
  }, [load]);

  // Real-time refresh: debounce-reload on any agent event for this channel.
  // The PR chip also refreshes without a channel switch: with `fresh` right
  // after an agent run completes (a new PR is most likely, bypass the backend
  // cache), and from the (poller-invalidated) cache on branch/commit changes.
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const onEvent = useCallback(
    (event: WSEvent) => {
      // PR events come for every channel; only this one's updates the PR/MR tab.
      if (event.type === "channel.pr") {
        if (event.channel_id === channelId) setPRStatus(event.data as PRStatus);
        return;
      }
      if (debounceRef.current) clearTimeout(debounceRef.current);
      debounceRef.current = setTimeout(load, 1_000);
      if (event.type === "agent.status" && (event.data as AgentStatusData | undefined)?.status !== "running") {
        loadPR(true);
      } else if (event.type === "channel.updated") {
        loadPR();
      }
    },
    [load, loadPR, channelId],
  );
  useEffect(
    () => () => {
      if (debounceRef.current) clearTimeout(debounceRef.current);
    },
    [],
  );
  useEventStream({ channelId, onEvent });

  const toggleFile = useCallback((key: string) => {
    setExpandedFiles((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  }, []);

  const expandAll = useCallback(() => {
    if (data) {
      setExpandedFiles(new Set(data.files.map(fileKey)));
    }
  }, [data]);

  const collapseAll = useCallback(() => {
    setExpandedFiles(new Set());
  }, []);

  const handleMouseDown = useCallback(
    (e: React.MouseEvent) => {
      e.preventDefault();
      setResizing(true);
      const startX = e.clientX;
      const startWidth = width;

      let lastWidth = startWidth;
      const onMouseMove = (ev: MouseEvent) => {
        const maxWidth = window.innerWidth * MAX_WIDTH_PERCENT;
        const newWidth = Math.min(maxWidth, Math.max(MIN_WIDTH, startWidth - (ev.clientX - startX)));
        lastWidth = newWidth;
        setWidth(newWidth);
      };

      const onMouseUp = () => {
        setResizing(false);
        saveWidth(lastWidth);
        document.removeEventListener("mousemove", onMouseMove);
        document.removeEventListener("mouseup", onMouseUp);
      };

      document.addEventListener("mousemove", onMouseMove);
      document.addEventListener("mouseup", onMouseUp);
    },
    [width],
  );

  const handleFileContextMenu = useCallback((e: React.MouseEvent, path: string) => {
    setFileContextMenu({ x: e.clientX, y: e.clientY, path });
  }, []);

  const totalFiles = data?.files.length ?? 0;
  const totalAdd = data?.total_additions ?? 0;
  const totalDel = data?.total_deletions ?? 0;

  const selectStyle: React.CSSProperties = {
    background: colors.surface,
    color: colors.textLight,
    border: `1px solid ${colors.border}`,
    borderRadius: 4,
    fontSize: 11,
    fontFamily: fonts.mono,
    padding: "1px 4px",
    outline: "none",
    maxWidth: 120,
    cursor: "pointer",
  };

  // Shown for this channel's PR/MR status only, not a previous channel's still loaded.
  // Refresh re-fetches the PR too (and with it its status): a fetch that failed
  // while the daemon restarted would otherwise hide the PR chip and PR/MR tab.
  const refresh = () => {
    if (gitMode !== "pr") load();
    loadPR(true);
  };
  const prShown = channelId && pr && prStatus?.channel_id === channelId ? prStatus : null;
  const prBadge = prShown ? prTabBadge(prShown) : null;

  const modeTabStyle = (active: boolean): React.CSSProperties => ({
    background: "none",
    border: "none",
    borderBottom: active ? `2px solid ${colors.active}` : "2px solid transparent",
    color: active ? colors.textLight : colors.textDim,
    cursor: "pointer",
    fontSize: 10,
    fontWeight: 700,
    textTransform: "uppercase",
    letterSpacing: 1,
    padding: "0 4px 2px",
    lineHeight: "20px",
    whiteSpace: "nowrap",
    flexShrink: 0,
  });

  // The PR/MR tab, while the branch has a PR/MR: its badge reads its status
  // from any other tab.
  const prTab = prShown && prBadge && (
    <button data-testid="git-panel-pr-tab" style={modeTabStyle(gitMode === "pr")} onClick={() => setGitMode("pr")}>
      {prShown.kind === "mr" ? "MR" : "PR"}
      {prBadge.text && <span style={{ marginLeft: 4, color: prToneColor(prBadge.tone, colors), fontFamily: fonts.mono, textTransform: "none", letterSpacing: 0 }}>{prBadge.text}</span>}
    </button>
  );

  // The file-count / +adds -dels counters next to the tabs. Mirrors the tabs'
  // vertical geometry (20px line + 4px bottom chrome) so the numbers sit on
  // the same optical line as the tab labels — a bare span would flex-center
  // ~2px lower because the tabs' underline chrome hangs below their text.
  const modeStatStyle: React.CSSProperties = {
    fontSize: 10,
    lineHeight: "20px",
    paddingBottom: 4,
    whiteSpace: "nowrap",
    flexShrink: 0,
  };

  const gitToolbar = (
    <div
      style={{
        display: "flex",
        flexDirection: "column",
        borderBottom: `1px solid ${colors.border}`,
        flexShrink: 0,
      }}
    >
      <div
        style={{
          display: "flex",
          alignItems: "center",
          gap: 4,
          padding: "3px 8px",
          height: 28,
          boxSizing: "border-box",
        }}
      >
        {/* Labels never wrap: a narrow pane scrolls the tabs sideways rather
            than growing them past the fixed-height row into the pane header. */}
        <span style={{ display: "flex", alignItems: "center", gap: 8, minWidth: 0, overflowX: "auto", scrollbarWidth: "none" }}>
          <button style={modeTabStyle(gitMode === "uncommitted")} onClick={() => setGitMode("uncommitted")}>
            Uncommitted Diff
          </button>
          <button style={modeTabStyle(gitMode === "branches")} onClick={() => setGitMode("branches")}>
            Branches Diff
          </button>
          <button
            style={modeTabStyle(gitMode === "commits")}
            onClick={() => {
              setGitMode("commits");
              setSelectedCommit(null);
            }}
          >
            Commits
          </button>
          {hasBranch && (
            <button style={modeTabStyle(gitMode === "branchlist")} onClick={() => setGitMode("branchlist")}>
              Branches
            </button>
          )}
          {hasBranch && (
            <button style={modeTabStyle(gitMode === "worktrees")} onClick={() => setGitMode("worktrees")}>
              Worktrees
            </button>
          )}
          {prTab}
          {gitMode !== "commits" && gitMode !== "worktrees" && gitMode !== "branchlist" && gitMode !== "pr" && totalFiles > 0 && (
            <span style={{ ...modeStatStyle, color: colors.textDim }}>{totalFiles}</span>
          )}
          {gitMode !== "commits" && gitMode !== "worktrees" && gitMode !== "branchlist" && gitMode !== "pr" && (totalAdd > 0 || totalDel > 0) && (
            <span style={{ ...modeStatStyle, fontFamily: fonts.mono }}>
              <span style={{ color: colors.diffAddText }}>+{totalAdd}</span> <span style={{ color: colors.diffDelText }}>-{totalDel}</span>
            </span>
          )}
        </span>
        <div style={{ flex: 1 }} />
        {/* Embedded in a pane: the root selector lives in the pane header and
            governs every tab. Standalone (no leafId): keep it in the toolbar. */}
        {leafId && roots.length > 1 && <PaneRootSelect leafId={leafId} roots={roots} value={rootIndex} onChange={setRootIndex} testId="git-panel-root-select" title="Workspace root" />}
        {!leafId && roots.length > 1 && (gitMode === "uncommitted" || gitMode === "branches" || gitMode === "commits") && (
          <span style={{ display: "inline-flex", alignItems: "center", gap: 6 }}>
            <span style={{ fontSize: 10, color: colors.textDim }}>root</span>
            <RootPicker roots={roots} value={rootIndex} onChange={setRootIndex} testId="git-panel-root-select" title="Workspace root" />
          </span>
        )}
        {pr && <PRChip pr={pr} colors={colors} />}
        {gitMode !== "worktrees" && gitMode !== "branchlist" && (
          <button onClick={refresh} title="Refresh" style={headerBtnStyle} onMouseEnter={hoverIn} onMouseLeave={hoverOut}>
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <path d="M21 12a9 9 0 1 1-3-6.7" />
              <polyline points="21,3 21,9 15,9" />
            </svg>
          </button>
        )}
      </div>
      {gitMode === "branches" && (
        <div style={{ display: "flex", alignItems: "center", gap: 6, padding: "3px 8px", fontSize: 11, color: colors.textDim }}>
          <select value={targetBranch} onChange={(e) => setTargetBranch(e.target.value)} style={selectStyle} title="Changes from">
            {!targetBranch && <option value="">from…</option>}
            {branches.map((b) => (
              <option key={b} value={b}>
                {b}
              </option>
            ))}
          </select>
          <span style={{ color: colors.textDim, fontSize: 11, flexShrink: 0 }}>→</span>
          <select value={sourceBranch} onChange={(e) => setSourceBranch(e.target.value)} style={selectStyle} title="Land into">
            {!sourceBranch && <option value="">into…</option>}
            {branches.map((b) => (
              <option key={b} value={b}>
                {b}
              </option>
            ))}
          </select>
        </div>
      )}
      {gitMode === "commits" && (
        <div style={{ display: "flex", alignItems: "center", gap: 6, padding: "3px 8px", fontSize: 11, color: colors.textDim }}>
          <select value={commitBranch} onChange={(e) => setCommitBranch(e.target.value)} style={selectStyle} title="Branch">
            {branches.map((b) => (
              <option key={b} value={b}>
                {b}
              </option>
            ))}
          </select>
        </div>
      )}
    </div>
  );

  const diffContent = (
    <DiffViewer
      key={diffVersion}
      channelId={channelId}
      files={data?.files ?? []}
      parsedFiles={parsedFiles}
      expandedFiles={expandedFiles}
      loading={loading}
      hasData={data !== null}
      totalFiles={totalFiles}
      onToggleFile={toggleFile}
      onExpandAll={expandAll}
      onCollapseAll={collapseAll}
      onFileContextMenu={handleFileContextMenu}
      rootIndex={rootIndex}
    />
  );

  // The list stays mounted under an open commit so going back keeps its
  // scroll position and loaded pages.
  const commitsContent = (
    <>
      {selectedCommit && channelId && (
        <CommitDiffView channelId={channelId} commit={selectedCommit} rootIndex={rootIndex} onBack={() => setSelectedCommit(null)} onFileContextMenu={handleFileContextMenu} />
      )}
      <div style={{ flex: 1, minHeight: 0, flexDirection: "column", display: selectedCommit ? "none" : "flex" }}>
        <CommitHistory commits={commits} commitsLoading={commitsLoading} onLoadMore={loadMoreCommits} onSelect={setSelectedCommit} />
      </div>
    </>
  );

  const worktreesContent = channelId ? (
    <WorktreesPanel channelId={channelId} isWorktree={isWorktree ?? false} hasBranch={hasBranch ?? false} onImportWorktree={onImportWorktree} onSelectThread={onSelectThread} />
  ) : null;

  const branchesContent = channelId ? (
    <BranchesPanel channelId={channelId} isWorktree={isWorktree ?? false} hasBranch={hasBranch ?? false} onSelectThread={onSelectThread} onBranchChanged={onStatusChange} />
  ) : null;

  const prContent =
    channelId && prShown ? (
      <PRPanel key={channelId} channelId={channelId} status={prShown} colors={colors} onChanged={() => loadPRStatus(channelId)} />
    ) : (
      <div style={{ padding: 12, fontSize: 12, color: colors.textDim }}>No status for this branch's PR/MR.</div>
    );

  const contextMenuOverlay = fileContextMenu && (
    <ContextMenu
      x={fileContextMenu.x}
      y={fileContextMenu.y}
      items={[
        ...(channelId
          ? [
              {
                label: "Open file",
                onClick: () => {
                  const detail: FileLinkOpenDetail = {
                    channelId,
                    target: { rootIndex: 0, relPath: fileContextMenu.path },
                    line: null,
                  };
                  window.dispatchEvent(new CustomEvent<FileLinkOpenDetail>("loop:open-file", { detail }));
                },
              },
            ]
          : []),
        { label: "Copy relative path", onClick: () => navigator.clipboard.writeText(fileContextMenu.path) },
        { label: "Copy absolute path", onClick: () => navigator.clipboard.writeText(tildePath((dirPath || "") + "/" + fileContextMenu.path, homeDir)) },
      ]}
      onClose={() => setFileContextMenu(null)}
    />
  );

  if (embedded) {
    return (
      <div data-testid="git-panel" style={{ flex: 1, display: "flex", flexDirection: "column", overflow: "hidden", backgroundColor: colors.sidebar, zoom: fontSizes.panels / 12 }}>
        {gitToolbar}
        {gitMode === "pr" ? prContent : gitMode === "branchlist" ? branchesContent : gitMode === "worktrees" ? worktreesContent : gitMode === "commits" ? commitsContent : diffContent}
        {contextMenuOverlay}
      </div>
    );
  }

  return (
    <div
      data-testid="git-panel"
      ref={panelRef}
      style={{
        width: maximized ? "100%" : width,
        minWidth: maximized ? 0 : MIN_WIDTH,
        maxWidth: maximized ? "none" : `${MAX_WIDTH_PERCENT * 100}vw`,
        flex: maximized ? 1 : undefined,
        flexShrink: maximized ? undefined : 1,
        backgroundColor: colors.sidebar,
        zoom: fontSizes.panels / 12,
        display: "flex",
        flexDirection: "column",
        overflow: "hidden",
        position: "relative",
        userSelect: resizing ? "none" : undefined,
        borderLeft: maximized ? "none" : `1px solid ${colors.border}`,
      }}
    >
      {/* Resize handle (left edge) — hidden when maximized */}
      {!maximized && (
        <div
          onMouseDown={handleMouseDown}
          style={{
            position: "absolute",
            top: 0,
            left: 0,
            width: 4,
            height: "100%",
            cursor: "col-resize",
            backgroundColor: resizing ? colors.textDim : "transparent",
            zIndex: 1,
          }}
          onMouseEnter={(e) => {
            (e.currentTarget as HTMLDivElement).style.backgroundColor = colors.textDim;
          }}
          onMouseLeave={(e) => {
            if (!resizing) (e.currentTarget as HTMLDivElement).style.backgroundColor = "transparent";
          }}
        />
      )}

      {/* Drag region for macOS title bar alignment */}
      <div
        style={{
          height: 38,
          flexShrink: 0,
          display: "flex",
          alignItems: "center",
          paddingLeft: maximized && !sidebarOpen ? 76 : maximized ? 4 : 0,
          WebkitAppRegion: "drag",
        }}
      >
        {maximized && onToggleSidebar && (
          <button
            onClick={onToggleSidebar}
            title="Toggle sidebar"
            style={{
              background: "none",
              border: "none",
              color: colors.textDim,
              cursor: "pointer",
              padding: "2px 4px",
              lineHeight: 1,
              borderRadius: 4,
              display: "flex",
              alignItems: "center",
              WebkitAppRegion: "no-drag",
            }}
          >
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round">
              <rect x="3" y="3" width="18" height="18" rx="3" />
              <line x1="9" y1="3" x2="9" y2="21" />
              {sidebarOpen ? <polyline points="15,9 12,12 15,15" /> : <polyline points="13,9 16,12 13,15" />}
            </svg>
          </button>
        )}
        {maximized && onOpenPalette && (
          <button
            onClick={onOpenPalette}
            title="Search messages (Cmd+K)"
            style={{
              background: "none",
              border: `1px solid ${colors.border}`,
              color: colors.textDim,
              cursor: "pointer",
              padding: "2px 8px",
              lineHeight: 1,
              borderRadius: 4,
              display: "flex",
              alignItems: "center",
              gap: 4,
              fontSize: 11,
              fontFamily: fonts.mono,
              marginLeft: 6,
              WebkitAppRegion: "no-drag",
            }}
          >
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
              <circle cx="11" cy="11" r="8" />
              <line x1="21" y1="21" x2="16.65" y2="16.65" />
            </svg>
            <span style={{ opacity: 0.7 }}>{navigator.platform.includes("Mac") ? "\u2318K" : "Ctrl+K"}</span>
          </button>
        )}
        {maximized && dirPath && (
          <span
            style={{
              fontSize: 12,
              color: colors.textDim,
              overflow: "hidden",
              textOverflow: "ellipsis",
              whiteSpace: "nowrap",
              minWidth: 0,
              display: "flex",
              alignItems: "center",
              gap: 6,
              marginLeft: 12,
            }}
          >
            {dirPath}
            {branch && (
              <>
                <span style={{ color: colors.border, flexShrink: 0 }}>|</span>
                <span style={{ fontSize: 11, color: colors.active, fontFamily: fonts.mono, flexShrink: 0 }}>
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
              </>
            )}
            {pr && <PRChip pr={pr} colors={colors} />}
          </span>
        )}
        <div style={{ flex: 1 }} />
      </div>

      {/* Header — sized to match the main toolbar height so bottom borders align */}
      <div
        style={{
          display: "flex",
          flexDirection: "column",
          borderBottom: `1px solid ${colors.border}`,
          flexShrink: 0,
        }}
      >
        <div
          style={{
            display: "flex",
            alignItems: "center",
            justifyContent: "space-between",
            padding: "3px 12px",
            flexShrink: 0,
            boxSizing: "border-box",
            height: 35,
          }}
        >
          <div style={{ display: "flex", alignItems: "center", gap: 8, minWidth: 0, overflow: "hidden" }}>
            {maximized && tabBar}
            {!maximized && (
              <>
                <button style={modeTabStyle(gitMode === "uncommitted")} onClick={() => setGitMode("uncommitted")}>
                  Uncommitted Diff
                </button>
                <button style={modeTabStyle(gitMode === "branches")} onClick={() => setGitMode("branches")}>
                  Branches Diff
                </button>
                <button
                  style={modeTabStyle(gitMode === "commits")}
                  onClick={() => {
                    setGitMode("commits");
                    setSelectedCommit(null);
                  }}
                >
                  Commits
                </button>
                {hasBranch && (
                  <button style={modeTabStyle(gitMode === "branchlist")} onClick={() => setGitMode("branchlist")}>
                    Branches
                  </button>
                )}
                {hasBranch && (
                  <button style={modeTabStyle(gitMode === "worktrees")} onClick={() => setGitMode("worktrees")}>
                    Worktrees
                  </button>
                )}
                {prTab}
                {gitMode !== "commits" && gitMode !== "worktrees" && gitMode !== "branchlist" && gitMode !== "pr" && totalFiles > 0 && (
                  <span style={{ ...modeStatStyle, color: colors.textDim }}>{totalFiles}</span>
                )}
                {gitMode !== "commits" && gitMode !== "worktrees" && gitMode !== "branchlist" && gitMode !== "pr" && (totalAdd > 0 || totalDel > 0) && (
                  <span style={{ ...modeStatStyle, fontFamily: fonts.mono }}>
                    <span style={{ color: colors.diffAddText }}>+{totalAdd}</span> <span style={{ color: colors.diffDelText }}>-{totalDel}</span>
                  </span>
                )}
              </>
            )}
          </div>
          <div style={{ display: "flex", alignItems: "center", gap: 4 }}>
            {maximized && (
              <span style={{ display: "flex", alignItems: "center", gap: 8, marginRight: 8 }}>
                <button style={modeTabStyle(gitMode === "uncommitted")} onClick={() => setGitMode("uncommitted")}>
                  Uncommitted Diff
                </button>
                <button style={modeTabStyle(gitMode === "branches")} onClick={() => setGitMode("branches")}>
                  Branches Diff
                </button>
                <button
                  style={modeTabStyle(gitMode === "commits")}
                  onClick={() => {
                    setGitMode("commits");
                    setSelectedCommit(null);
                  }}
                >
                  Commits
                </button>
                {hasBranch && (
                  <button style={modeTabStyle(gitMode === "branchlist")} onClick={() => setGitMode("branchlist")}>
                    Branches
                  </button>
                )}
                {hasBranch && (
                  <button style={modeTabStyle(gitMode === "worktrees")} onClick={() => setGitMode("worktrees")}>
                    Worktrees
                  </button>
                )}
                {prTab}
                {gitMode !== "commits" && gitMode !== "worktrees" && gitMode !== "branchlist" && gitMode !== "pr" && totalFiles > 0 && (
                  <span style={{ ...modeStatStyle, color: colors.textDim }}>{totalFiles}</span>
                )}
                {gitMode !== "commits" && gitMode !== "worktrees" && gitMode !== "branchlist" && gitMode !== "pr" && (totalAdd > 0 || totalDel > 0) && (
                  <span style={{ ...modeStatStyle, fontFamily: fonts.mono }}>
                    <span style={{ color: colors.diffAddText }}>+{totalAdd}</span> <span style={{ color: colors.diffDelText }}>-{totalDel}</span>
                  </span>
                )}
              </span>
            )}
            {gitMode !== "worktrees" && (
              <button onClick={refresh} title="Refresh" style={headerBtnStyle} onMouseEnter={hoverIn} onMouseLeave={hoverOut}>
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M21 12a9 9 0 1 1-3-6.7" />
                  <polyline points="21,3 21,9 15,9" />
                </svg>
              </button>
            )}
            {onToggleMaximize && (
              <button onClick={onToggleMaximize} title={maximized ? "Restore panel" : "Maximize panel"} style={headerBtnStyle} onMouseEnter={hoverIn} onMouseLeave={hoverOut}>
                {maximized ? (
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                    <polyline points="4,14 10,14 10,20" />
                    <polyline points="20,10 14,10 14,4" />
                    <line x1="14" y1="10" x2="21" y2="3" />
                    <line x1="3" y1="21" x2="10" y2="14" />
                  </svg>
                ) : (
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                    <polyline points="15,3 21,3 21,9" />
                    <polyline points="9,21 3,21 3,15" />
                    <line x1="21" y1="3" x2="14" y2="10" />
                    <line x1="3" y1="21" x2="10" y2="14" />
                  </svg>
                )}
              </button>
            )}
            <button onClick={onClose} title="Close panel" style={headerBtnStyle} onMouseEnter={hoverIn} onMouseLeave={hoverOut}>
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                <line x1="18" y1="6" x2="6" y2="18" />
                <line x1="6" y1="6" x2="18" y2="18" />
              </svg>
            </button>
          </div>
        </div>
        {gitMode === "branches" && (
          <div style={{ display: "flex", alignItems: "center", gap: 6, padding: "3px 12px", fontSize: 11, color: colors.textDim }}>
            <select value={targetBranch} onChange={(e) => setTargetBranch(e.target.value)} style={selectStyle} title="Changes from">
              {!targetBranch && <option value="">from…</option>}
              {branches.map((b) => (
                <option key={b} value={b}>
                  {b}
                </option>
              ))}
            </select>
            <span style={{ color: colors.textDim, fontSize: 11, flexShrink: 0 }}>→</span>
            <select value={sourceBranch} onChange={(e) => setSourceBranch(e.target.value)} style={selectStyle} title="Land into">
              {!sourceBranch && <option value="">into…</option>}
              {branches.map((b) => (
                <option key={b} value={b}>
                  {b}
                </option>
              ))}
            </select>
          </div>
        )}
        {gitMode === "commits" && (
          <div style={{ display: "flex", alignItems: "center", gap: 6, padding: "3px 12px", fontSize: 11, color: colors.textDim }}>
            <select value={commitBranch} onChange={(e) => setCommitBranch(e.target.value)} style={selectStyle} title="Branch">
              {branches.map((b) => (
                <option key={b} value={b}>
                  {b}
                </option>
              ))}
            </select>
          </div>
        )}
      </div>

      {/* File list + diffs / Commits / Worktrees / PR/MR */}
      {gitMode === "pr" ? prContent : gitMode === "branchlist" ? branchesContent : gitMode === "worktrees" ? worktreesContent : gitMode === "commits" ? commitsContent : diffContent}
      {contextMenuOverlay}
    </div>
  );
}

// PRChip is a small inline button linking to the open PR. State badge mirrors
// GitHub: green dot for open, grey for draft, purple for merged, red for
// closed. Clicking opens the PR URL in the user's browser.
function PRChip({ pr, colors }: { pr: PRInfo; colors: ColorPalette }) {
  const { dot } = prState(pr, colors.textDim);
  const title = prSummary(pr);
  return (
    <a
      href={pr.url}
      onClick={(e) => {
        e.preventDefault();
        window.open(pr.url, "_blank", "noopener,noreferrer");
      }}
      title={title}
      style={{
        display: "inline-flex",
        alignItems: "center",
        gap: 4,
        padding: "1px 6px",
        borderRadius: 10,
        border: `1px solid ${colors.border}`,
        background: colors.surface,
        color: colors.textLight,
        fontSize: 10,
        fontFamily: fonts.mono,
        textDecoration: "none",
        flexShrink: 0,
      }}
    >
      <span style={{ width: 6, height: 6, borderRadius: 3, background: dot, flexShrink: 0 }} />
      {prKind(pr)} {prRef(pr)}
    </a>
  );
}
