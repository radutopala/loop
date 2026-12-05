import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { forkThread, type TagCount } from "../../api/channels";
import { setGlobalConfigValue } from "../../api/configApi";
import { useTheme } from "../../ThemeContext";
import type { Channel, ImageBuildStatusData, ImageUpdateAvailableData, UpdateStatus } from "../../types";
import { logErr } from "../../utils/log";
import { openExternalUrl } from "../../utils/openExternal";
import { storageGetJSON, storageSetJSON } from "../../utils/storage";
import type { MenuItem } from "../shared/ContextMenu";
import { ContextMenu } from "../shared/ContextMenu";
import type { OpenPRHandler } from "../shared/OpenPRs";
import { pruneToLit } from "./attention";
import { ChannelList } from "./ChannelList";
import { pruneCollapsed } from "./collapse";
import { DescriptionDialog } from "./DescriptionDialog";
import type { PillKind } from "./pills";
import { ShownPillsContext, SIDEBAR_PILLS, shownPills } from "./pills";
import { RenameThreadDialog } from "./RenameThreadDialog";
import { type SectionKey, SectionTabs, SessionSections } from "./SessionSections";
import { SidebarFooter } from "./SidebarFooter";
import { SidebarHeader } from "./SidebarHeader";
import { activeSessions, isSearching, isTaskThread, matchesSearch, parseSearch, recentSessions, sessionContext } from "./sessions";
import { SIDEBAR_MIN_WIDTH, savedSidebarWidth } from "./sidebarWidth";
import { TagsDialog } from "./TagsDialog";
import { TicketDialog } from "./TicketDialog";

const MIN_WIDTH = SIDEBAR_MIN_WIDTH;
const MAX_WIDTH_PERCENT = 0.25;
const ORDER_STORAGE_KEY = "loop-channel-order";
// Per-parent thread/worktree order, keyed by parent channel id. Client-side
// only (localStorage), mirroring the channel-order approach — the backend
// returns threads alphabetically and stays the source of truth for membership.
const THREAD_ORDER_STORAGE_KEY = "loop-thread-order";
// Which sidebar tab is open: Recent or Tree.
const TAB_STORAGE_KEY = "loop-sidebar-tab";

// Whether task threads are hidden, per tab.
const HIDE_TASKS_STORAGE_KEY = "loop-sidebar-hide-tasks";

// Width the sidebar was last dragged to.
const WIDTH_STORAGE_KEY = "loop-sidebar-width";

function loadWidth(): number {
  return savedSidebarWidth(storageGetJSON<unknown>(WIDTH_STORAGE_KEY));
}

// Whether the sidebar shows only the rows that need you (a lit pill).
const NEEDS_YOU_STORAGE_KEY = "loop-sidebar-needs-you";

function loadHideTasks(): Record<SectionKey, boolean> {
  const v = storageGetJSON<boolean | Partial<Record<SectionKey, boolean>>>(HIDE_TASKS_STORAGE_KEY);
  // A plain boolean is from before the filter was per tab.
  if (typeof v === "boolean") return { recent: v, tree: v };
  return { recent: v?.recent === true, tree: v?.tree === true };
}

// Tree until a tab is picked.
function loadTab(): SectionKey {
  return storageGetJSON<SectionKey>(TAB_STORAGE_KEY) === "recent" ? "recent" : "tree";
}

function loadOrder(): string[] {
  return storageGetJSON<string[]>(ORDER_STORAGE_KEY) ?? [];
}

function saveOrder(ids: string[]) {
  storageSetJSON(ORDER_STORAGE_KEY, ids);
}

function loadThreadOrder(): Record<string, string[]> {
  return storageGetJSON<Record<string, string[]>>(THREAD_ORDER_STORAGE_KEY) ?? {};
}

function saveThreadOrder(order: Record<string, string[]>) {
  storageSetJSON(THREAD_ORDER_STORAGE_KEY, order);
}

function sortByOrder(channels: Channel[], order: string[]): Channel[] {
  if (order.length === 0) return channels;
  const indexMap = new Map(order.map((id, i) => [id, i]));
  return [...channels].sort((a, b) => {
    const ai = indexMap.get(a.id) ?? Infinity;
    const bi = indexMap.get(b.id) ?? Infinity;
    return ai - bi;
  });
}

interface ContextMenuState {
  x: number;
  y: number;
  items: MenuItem[];
}

interface SidebarProps {
  channels: Channel[];
  selectedId: string | null;
  collapsed: boolean;
  onSelect: (id: string) => void;
  onCreateChannel: (name: string) => void;
  onCreateThread: (parentId: string, name: string) => void;
  onCreateWorktree?: (channelId: string, branch: string) => void;
  onOpenPR?: OpenPRHandler;
  /** Imports an existing worktree of the channel's repo as a thread. */
  onImportWorktree?: (channelId: string, worktreePath: string) => void;
  onDeleteThread: (threadId: string) => void;
  onRenameThread?: (threadId: string, newName: string) => void;
  /** Sets what a thread is for; empty clears it. */
  onSetDescription?: (threadId: string, description: string) => void;
  onSetTicketURL?: (channelId: string, ticketURL: string) => void;
  /** Adds and removes a channel's or thread's tags. */
  onEditTags?: (channelId: string, add: string[], remove: string[]) => void;
  /** Loads the tags in use, for the Tags dialog to offer. */
  loadTags?: () => Promise<TagCount[]>;
  onSetLocked?: (channelId: string, locked: boolean) => void;
  onDeleteBatch?: (ids: string[]) => void;
  onOpenDirectory?: (dirPath: string) => void;
  onOpenSettings?: () => void;
  onOpenConfig?: (dirPath: string) => void;
  onOpenReadme?: () => void;
  onOpenContainers?: () => void;
  onOpenTasks?: () => void;
  onOpenWorkflows?: () => void;
  onOpenShares?: () => void;
  shareCount?: number;
  updateStatus?: UpdateStatus | null;
  onDownloadUpdate?: () => void;
  onInstallUpdate?: () => void;
  /** Real-time running status from the app-level chat state store. */
  isRunningMapRef?: React.RefObject<Map<string, string>>;
  /** Channels with unread agent completions. */
  unreadIdsRef?: React.RefObject<Set<string>>;
  /** Channels with at least one pending gate approval (chat or terminal). */
  pillsRef?: React.RefObject<Map<PillKind, Set<string>>>;
  /** Channels with a loaded review session (status=ready). */
  /** Channels parked on an AskUserQuestion card. */
  unreadCount?: number;
  onMarkAllRead?: () => void;
  imageBuildStatus?: ImageBuildStatusData | null;
  imageUpdateAvailable?: ImageUpdateAvailableData | null;
  onRebuildImage?: () => void;
  onToggleSidebar?: () => void;
}

export function Sidebar({
  channels,
  selectedId,
  collapsed,
  onSelect,
  onCreateChannel,
  onCreateThread,
  onCreateWorktree,
  onOpenPR,
  onImportWorktree,
  onDeleteThread,
  onRenameThread,
  onSetDescription,
  onSetTicketURL,
  onEditTags,
  loadTags,
  onSetLocked,
  onDeleteBatch,
  onOpenDirectory,
  onOpenSettings,
  onOpenConfig,
  onOpenReadme,
  onOpenContainers,
  onOpenTasks,
  onOpenWorkflows,
  onOpenShares,
  shareCount,
  updateStatus,
  onDownloadUpdate,
  onInstallUpdate,
  isRunningMapRef,
  unreadIdsRef,
  pillsRef,
  unreadCount,
  onMarkAllRead,
  imageBuildStatus,
  imageUpdateAvailable,
  onRebuildImage,
  onToggleSidebar,
}: SidebarProps) {
  // hiddenPills are the pill kinds turned off, the global config's desktop.hidden_pills.
  const { colors, fontSizes, hiddenPills, setHiddenPills } = useTheme();
  const [width, setWidth] = useState(loadWidth);
  const [resizing, setResizing] = useState(false);
  const [contextMenu, setContextMenu] = useState<ContextMenuState | null>(null);
  const [renaming, setRenaming] = useState<Channel | null>(null);
  const [describing, setDescribing] = useState<Channel | null>(null);
  const [ticketing, setTicketing] = useState<Channel | null>(null);
  const [tagging, setTagging] = useState<Channel | null>(null);
  const [channelOrder, setChannelOrder] = useState<string[]>(loadOrder);
  const [dragOverId, setDragOverId] = useState<string | null>(null);
  const [threadOrder, setThreadOrder] = useState<Record<string, string[]>>(loadThreadOrder);
  const [threadDragOverId, setThreadDragOverId] = useState<string | null>(null);
  const draggedThreadRef = useRef<{ id: string; parentId: string } | null>(null);
  const [creatingChannel, setCreatingChannel] = useState(false);
  const [newChannelName, setNewChannelName] = useState("");
  const [searchQuery, setSearchQuery] = useState("");
  const [selectMode, setSelectMode] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const newChannelInputRef = useRef<HTMLInputElement>(null);
  const draggedIdRef = useRef<string | null>(null);
  const sidebarRef = useRef<HTMLDivElement>(null);
  const [tab, setTab] = useState<SectionKey>(loadTab);
  const [hideTasks, setHideTasks] = useState(loadHideTasks);
  const [needsYouOnly, setNeedsYouOnly] = useState(() => storageGetJSON<boolean>(NEEDS_YOU_STORAGE_KEY) === true);
  const pills = useMemo(() => shownPills(hiddenPills), [hiddenPills]);
  // When each session was last seen active. A run that just ended counts
  // as recent activity before the next channel refresh brings its newest
  // message's time.
  const seenActiveAtRef = useRef(new Map<string, number>());

  // Forget the collapsed rows that are gone. An empty list is a sidebar
  // still loading, not one whose rows were all deleted.
  useEffect(() => {
    if (channels.length > 0) pruneCollapsed(new Set(channels.map((c) => c.id)));
  }, [channels]);

  const changeTab = useCallback((next: SectionKey) => {
    setTab(next);
    storageSetJSON(TAB_STORAGE_KEY, next);
  }, []);

  const toggleHideTasks = useCallback((section: SectionKey) => {
    setHideTasks((prev) => {
      const next = { ...prev, [section]: !prev[section] };
      storageSetJSON(HIDE_TASKS_STORAGE_KEY, next);
      return next;
    });
  }, []);

  const toggleNeedsYouOnly = useCallback(() => {
    setNeedsYouOnly((prev) => {
      storageSetJSON(NEEDS_YOU_STORAGE_KEY, !prev);
      return !prev;
    });
  }, []);

  const togglePill = useCallback(
    (kind: PillKind) => {
      const next = hiddenPills.includes(kind) ? hiddenPills.filter((k) => k !== kind) : [...hiddenPills, kind];
      setHiddenPills(next);
      setGlobalConfigValue(["desktop", "hidden_pills"], next).catch(logErr("saving the hidden sidebar pills"));
    },
    [hiddenPills, setHiddenPills],
  );

  const pickPills = useCallback(
    (e: React.MouseEvent) => {
      e.preventDefault();
      const items: MenuItem[] = SIDEBAR_PILLS.map((p) => ({
        label: p.label,
        hint: p.hint,
        checked: !hiddenPills.includes(p.kind),
        onClick: () => togglePill(p.kind),
      }));
      setContextMenu({ x: e.clientX, y: e.clientY, items });
    },
    [hiddenPills, togglePill],
  );

  const toggleSelected = useCallback((id: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  // The header shows its Delete button only while something is picked.
  const handleBatchDelete = useCallback(() => {
    onDeleteBatch?.([...selected]);
    setSelected(new Set());
    setSelectMode(false);
  }, [selected, onDeleteBatch]);

  const handleDragStart = useCallback((channelId: string) => {
    draggedIdRef.current = channelId;
  }, []);

  const handleDragOver = useCallback((e: React.DragEvent, channelId: string) => {
    // Only accept channel-on-channel drops. When a thread is being dragged
    // (draggedThreadRef set, draggedIdRef null), skip preventDefault so the
    // channel row is a non-target and the cursor shows "no-drop".
    if (!draggedIdRef.current) return;
    e.preventDefault();
    setDragOverId(channelId);
  }, []);

  const handleDrop = useCallback(
    (e: React.DragEvent, targetId: string) => {
      e.preventDefault();
      setDragOverId(null);
      const sourceId = draggedIdRef.current;
      draggedIdRef.current = null;
      if (!sourceId || sourceId === targetId) return;

      const topLevel = channels.filter((c) => !c.parent_id && (c.name || c.dir_path));
      const currentIds = sortByOrder(topLevel, channelOrder).map((c) => c.id);
      const fromIdx = currentIds.indexOf(sourceId);
      const toIdx = currentIds.indexOf(targetId);
      if (fromIdx === -1 || toIdx === -1) return;

      currentIds.splice(fromIdx, 1);
      currentIds.splice(toIdx, 0, sourceId);
      setChannelOrder(currentIds);
      saveOrder(currentIds);
    },
    [channels, channelOrder],
  );

  const handleDragEnd = useCallback(() => {
    draggedIdRef.current = null;
    setDragOverId(null);
  }, []);

  // Thread/worktree drag-reorder within a single parent channel. Reorders are
  // persisted per-parent in localStorage; cross-parent drops are ignored.
  const handleThreadDragStart = useCallback((threadId: string, parentId: string) => {
    draggedThreadRef.current = { id: threadId, parentId };
  }, []);

  const handleThreadDragOver = useCallback((e: React.DragEvent, threadId: string, parentId: string) => {
    // Only show a drop indicator on a sibling under the SAME parent. A channel
    // drag (no thread ref) or hovering a thread in another channel is a
    // non-target, so skip preventDefault and the cursor shows no-drop.
    const src = draggedThreadRef.current;
    if (!src || src.parentId !== parentId) return;
    e.preventDefault();
    e.stopPropagation();
    setThreadDragOverId(threadId);
  }, []);

  const handleThreadDrop = useCallback(
    (e: React.DragEvent, targetId: string, parentId: string) => {
      // Not a thread drag (e.g. a channel dropped over a thread row): let the
      // event bubble to the channel row's drop handler instead of swallowing it.
      if (!draggedThreadRef.current) return;
      e.preventDefault();
      e.stopPropagation();
      setThreadDragOverId(null);
      const src = draggedThreadRef.current;
      draggedThreadRef.current = null;
      // Only reorder among siblings of the same parent — no cross-parent moves.
      if (src.id === targetId || src.parentId !== parentId) return;

      const siblings = channels.filter((c) => c.parent_id === parentId);
      const ids = sortByOrder(siblings, threadOrder[parentId] ?? []).map((c) => c.id);
      const from = ids.indexOf(src.id);
      const to = ids.indexOf(targetId);
      if (from === -1 || to === -1) return;
      ids.splice(from, 1);
      ids.splice(to, 0, src.id);
      setThreadOrder((prev) => {
        const next = { ...prev, [parentId]: ids };
        saveThreadOrder(next);
        return next;
      });
    },
    [channels, threadOrder],
  );

  const handleThreadDragEnd = useCallback(() => {
    draggedThreadRef.current = null;
    setThreadDragOverId(null);
  }, []);

  const handleContextMenu = useCallback(
    (e: React.MouseEvent, channel: Channel) => {
      e.preventDefault();
      const isDm = channel.name === "dm" && !channel.parent_id;
      const isThread = !!channel.parent_id;
      const items: MenuItem[] = [
        {
          label: "Copy Link",
          onClick: () => navigator.clipboard.writeText(`loop://channel/${channel.id}`),
        },
        {
          label: isThread ? "Copy Thread ID" : "Copy Channel ID",
          onClick: () => navigator.clipboard.writeText(channel.id),
        },
      ];
      // The popup can't be clicked through, so its ticket opens from here.
      const ticketURL = channel.ticket_url?.trim();
      if (ticketURL) {
        items.push({ label: "Open Ticket", onClick: () => openExternalUrl(ticketURL) });
      }
      // Fork is offered for threads (incl. worktree threads) only — it mirrors
      // the row's +fork action. It is non-destructive to the source (creates a
      // sibling on a forked session), so it stays available even when locked.
      if (isThread) {
        items.push({
          label: channel.worktree ? "Fork Worktree" : "Fork Thread",
          separator: true,
          onClick: () => {
            forkThread(channel.id)
              .then((newId) => onSelect(newId))
              .catch((err) => console.warn("[sidebar] fork thread failed:", err));
          },
        });
      }
      // Rename is offered for threads (incl. worktree threads) only — never the
      // DM, and not while locked (mirrors Delete: unlock first to confirm intent).
      if (isThread && !isDm && !channel.locked && onRenameThread) {
        items.push({
          label: channel.worktree ? "Rename Worktree" : "Rename Thread",
          onClick: () => setRenaming(channel),
        });
      }
      // Description too, but also while locked: it changes nothing on disk.
      if (isThread && !isDm && onSetDescription) {
        items.push({
          label: "Edit Description",
          onClick: () => setDescribing(channel),
        });
      }
      // Any row but the DM can be linked to a ticket, locked or not.
      if (!isDm && onSetTicketURL) {
        items.push({
          label: "Edit Ticket",
          onClick: () => setTicketing(channel),
        });
      }
      // Tags too: they're only for finding the row again.
      if (!isDm && onEditTags && loadTags) {
        items.push({
          label: "Edit Tags",
          onClick: () => setTagging(channel),
        });
      }
      if (!isDm && onSetLocked) {
        items.push({
          label: channel.locked ? "Unlock" : "Lock",
          separator: !isThread,
          onClick: () => onSetLocked(channel.id, !channel.locked),
        });
      }
      // Hide delete when locked: the operator must Unlock first to confirm
      // intent. This prevents accidental loss of work parked in long-running
      // threads.
      if (!isDm && !channel.locked) {
        items.push({
          label: isThread ? "Delete Thread" : "Delete Channel",
          danger: true,
          confirm: isThread ? "Delete this thread?" : "Delete this channel?",
          separator: !onSetLocked,
          onClick: () => onDeleteThread(channel.id),
        });
      }
      setContextMenu({ x: e.clientX, y: e.clientY, items });
    },
    [onDeleteThread, onRenameThread, onSetDescription, onSetTicketURL, onEditTags, loadTags, onSetLocked, onSelect],
  );

  const handleMouseDown = useCallback(
    (e: React.MouseEvent) => {
      e.preventDefault();
      setResizing(true);

      const startX = e.clientX;
      const startWidth = width;
      let lastWidth = width;

      const onMouseMove = (ev: MouseEvent) => {
        const maxWidth = window.innerWidth * MAX_WIDTH_PERCENT;
        lastWidth = Math.min(maxWidth, Math.max(MIN_WIDTH, startWidth + ev.clientX - startX));
        setWidth(lastWidth);
      };

      const onMouseUp = () => {
        setResizing(false);
        storageSetJSON(WIDTH_STORAGE_KEY, Math.round(lastWidth));
        document.removeEventListener("mousemove", onMouseMove);
        document.removeEventListener("mouseup", onMouseUp);
      };

      document.addEventListener("mousemove", onMouseMove);
      document.addEventListener("mouseup", onMouseUp);
    },
    [width],
  );

  const query = searchQuery;
  const searching = isSearching(query);
  const byId = new Map(channels.map((c) => [c.id, c]));
  const isRunning = (id: string) => !!byId.get(id)?.agent_running || !!byId.get(id)?.review_running || !!isRunningMapRef?.current?.has(id);
  const pillsFor = (id: string): PillKind[] => pills.filter((p) => pillsRef?.current?.get(p.kind)?.has(id)).map((p) => p.kind);
  // Hidden task threads take their sub-threads with them; one that's running
  // or waiting on you stays. Each tab has its own filter.
  const hidden = (c: Channel, section: SectionKey) => hideTasks[section] && isTaskThread(c) && !isRunning(c.id) && pillsFor(c.id).length === 0;
  const lit = (id: string) => pillsFor(id).length > 0;
  // Only a pill that holds an agent or review puts a session on top of Recent.
  const held = (id: string) => pills.some((p) => p.blocking && pillsRef?.current?.get(p.kind)?.has(id));
  // Select mode is about picking rows to delete, so the needs-you filter
  // steps aside for it rather than hiding rows you might want to pick.
  const needsYou = needsYouOnly && !selectMode;
  const allThreadsByParent = channels.reduce<Record<string, Channel[]>>((acc, c) => {
    if (c.parent_id && !hidden(c, "tree")) {
      (acc[c.parent_id] ??= []).push(c);
    }
    return acc;
  }, {});
  const threadsByParent = needsYou ? pruneToLit(allThreadsByParent, lit) : allThreadsByParent;
  const shownInTree = (c: Channel) => !needsYou || lit(c.id) || (threadsByParent[c.id]?.length ?? 0) > 0;
  // Apply the per-parent drag-reorder order; parents with no saved order keep
  // the backend's alphabetical order.
  for (const parentId of Object.keys(threadsByParent)) {
    const order = threadOrder[parentId];
    const list = threadsByParent[parentId];
    if (list && order && order.length > 0) {
      threadsByParent[parentId] = sortByOrder(list, order);
    }
  }

  // Separate DM channel (pinned at top) from regular channels.
  const dm = channels.find((c) => c.name === "dm" && !c.parent_id);
  const allTopLevel = sortByOrder(
    channels.filter((c) => !c.parent_id && (c.name || c.dir_path) && !(c.name === "dm" && !c.parent_id) && shownInTree(c)),
    channelOrder,
  );

  // Check if a thread or any of its sub-threads match the search query.
  const threadTreeMatches = (t: Channel): boolean => {
    if (matchesSearch(t, query)) return true;
    const subs = threadsByParent[t.id] ?? [];
    return subs.some(threadTreeMatches);
  };

  // When searching, show channels that match or have matching threads/sub-threads.
  const inSearch = (c: Channel) => !searching || matchesSearch(c, query) || (threadsByParent[c.id] ?? []).some(threadTreeMatches);
  const topLevel = allTopLevel.filter(inSearch);
  // The DM stays pinned on top through a text search, but not through a
  // tag:x it (or a thread in it) doesn't carry.
  const dmChannel = dm && shownInTree(dm) && (parseSearch(query).tags.length === 0 || inSearch(dm)) ? dm : undefined;

  // Filter threads when searching.
  const getFilteredThreads = (parentId: string): Channel[] => {
    const threads = threadsByParent[parentId] ?? [];
    if (!searching) return threads;
    const parent = parentId === dm?.id ? dm : allTopLevel.find((c) => c.id === parentId);
    if (parent && matchesSearch(parent, query)) return threads;
    return threads.filter(threadTreeMatches);
  };

  // Recent lists sessions from anywhere in the tree, the active ones on top
  // since they count as active now. Select mode is about the tree's
  // checkboxes, so it steps aside for it.
  const isUnread = (id: string) => unreadIdsRef?.current?.has(id) ?? false;
  const matchesQuery = (c: Channel) => matchesSearch(c, query, sessionContext(c, byId));
  const now = Date.now();
  const active = selectMode ? [] : activeSessions(channels, isRunning, held).filter((c) => matchesQuery(c) && (!needsYou || lit(c.id)));
  for (const c of active) seenActiveAtRef.current.set(c.id, now);
  const lastActivity = (c: Channel): number | undefined => Math.max(c.last_activity_at ?? 0, seenActiveAtRef.current.get(c.id) ?? 0) || undefined;
  const allRecent = selectMode ? [] : recentSessions(channels, lastActivity, now);
  const recent = allRecent.filter((c) => matchesQuery(c) && !hidden(c, "recent") && (!needsYou || lit(c.id)));
  // With nothing recent there's nothing to tab between, so only the tree
  // shows. Judged before the search and task filters, so neither can take
  // the tabs (and the way back) away. Select mode is about the tree's
  // checkboxes, so it shows only the tree too.
  const showTabs = allRecent.length > 0;
  const openTab: SectionKey = showTabs ? tab : "tree";
  const showTree = selectMode || openTab === "tree";

  if (collapsed) {
    return null;
  }

  return (
    <ShownPillsContext.Provider value={pills}>
      <div
        data-testid="sidebar"
        ref={sidebarRef}
        style={{
          width,
          minWidth: MIN_WIDTH,
          flexShrink: 0,
          backgroundColor: colors.sidebarNav,
          display: "flex",
          flexDirection: "column",
          overflow: "hidden",
          position: "relative",
          zoom: fontSizes.sidebar / 12,
          // Prevent text selection while dragging
          userSelect: resizing ? "none" : undefined,
          borderRadius: colors.islandRadius,
          boxShadow: colors.islandShadow,
          border: colors.islandBorder,
          ...(!colors.islandRadius && { borderRight: `1px solid ${colors.border}` }),
        }}
      >
        {/* Drag region over traffic lights area */}
        <div
          style={{
            height: 38,
            flexShrink: 0,
            WebkitAppRegion: "drag",
            position: "relative",
          }}
        >
          {onToggleSidebar && (
            <button
              onClick={onToggleSidebar}
              title="Collapse sidebar"
              style={{
                position: "absolute",
                right: 4,
                top: 10,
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
                <polyline points="15,9 12,12 15,15" />
              </svg>
            </button>
          )}
        </div>
        <SidebarHeader
          searchQuery={searchQuery}
          onSearchQueryChange={setSearchQuery}
          selectMode={selectMode}
          selectedCount={selected.size}
          onBatchDelete={handleBatchDelete}
          onEnterSelectMode={() => {
            setSelectMode(true);
            setSelected(new Set());
          }}
          onCancelSelectMode={() => {
            setSelectMode(false);
            setSelected(new Set());
          }}
          unreadCount={unreadCount}
          onMarkAllRead={onMarkAllRead}
          onNewProject={() => {
            setCreatingChannel(true);
            setNewChannelName("");
            setTimeout(() => newChannelInputRef.current?.focus(), 0);
          }}
          onOpenDirectory={onOpenDirectory}
          creatingChannel={creatingChannel}
          newChannelName={newChannelName}
          onNewChannelNameChange={setNewChannelName}
          onCreateChannel={(name) => {
            onCreateChannel(name);
            setCreatingChannel(false);
            setNewChannelName("");
          }}
          onCancelCreateChannel={() => {
            setCreatingChannel(false);
            setNewChannelName("");
          }}
          newChannelInputRef={newChannelInputRef}
        />
        <div data-sidebar-list style={{ flex: 1, overflowY: "auto", overflowX: "hidden", minHeight: 0 }}>
          {!selectMode && (
            <SectionTabs
              tab={openTab}
              showTabs={showTabs}
              recentCount={recent.length}
              onChange={changeTab}
              hideTasks={hideTasks}
              onToggleHideTasks={() => toggleHideTasks(openTab)}
              needsYouOnly={needsYouOnly}
              onToggleNeedsYouOnly={toggleNeedsYouOnly}
              onPickPills={pickPills}
            />
          )}
          {/* Recent has its own empty line. */}
          {needsYou && showTree && !dmChannel && topLevel.length === 0 && (
            <div data-testid="sidebar-needs-you-empty" style={{ padding: "8px 16px", fontSize: 11, color: colors.textDisabled }}>
              Nothing needs you right now
            </div>
          )}
          {!showTree && (
            <SessionSections
              active={active}
              recent={recent}
              byId={byId}
              selectedId={selectedId}
              isRunning={isRunning}
              pillsFor={pillsFor}
              isUnread={isUnread}
              lastActivity={lastActivity}
              onSelect={onSelect}
              onContextMenu={handleContextMenu}
            />
          )}
          {showTree && (
            <ChannelList
              dmChannel={dmChannel}
              topLevel={topLevel}
              selectedId={selectedId}
              onSelect={onSelect}
              onCreateThread={onCreateThread}
              onCreateWorktree={onCreateWorktree}
              onOpenPR={onOpenPR}
              onImportWorktree={onImportWorktree}
              threadReorder={{
                onDragStart: handleThreadDragStart,
                onDragOver: handleThreadDragOver,
                onDrop: handleThreadDrop,
                onDragEnd: handleThreadDragEnd,
                dragOverId: threadDragOverId,
              }}
              onOpenConfig={onOpenConfig}
              onContextMenu={handleContextMenu}
              onDragStart={handleDragStart}
              onDragOver={handleDragOver}
              onDrop={handleDrop}
              onDragEnd={handleDragEnd}
              dragOverId={dragOverId}
              getFilteredThreads={getFilteredThreads}
              threadsByParent={threadsByParent}
              selectMode={selectMode}
              checkedIds={selected}
              onToggleCheck={toggleSelected}
              isRunningMapRef={isRunningMapRef}
              unreadIdsRef={unreadIdsRef}
              pillsRef={pillsRef}
              expandAll={searching || needsYou}
            />
          )}
        </div>

        <SidebarFooter
          updateStatus={updateStatus}
          onDownloadUpdate={onDownloadUpdate}
          onInstallUpdate={onInstallUpdate}
          imageBuildStatus={imageBuildStatus}
          imageUpdateAvailable={imageUpdateAvailable}
          onRebuildImage={onRebuildImage}
          onOpenSettings={onOpenSettings}
          onOpenTasks={onOpenTasks}
          onOpenWorkflows={onOpenWorkflows}
          onOpenShares={onOpenShares}
          shareCount={shareCount}
          onOpenContainers={onOpenContainers}
          onOpenReadme={onOpenReadme}
        />

        {contextMenu && <ContextMenu x={contextMenu.x} y={contextMenu.y} items={contextMenu.items} onClose={() => setContextMenu(null)} />}

        {renaming && (
          <RenameThreadDialog
            currentName={renaming.name}
            isWorktree={!!renaming.worktree}
            onCancel={() => setRenaming(null)}
            onSubmit={(newName) => {
              onRenameThread?.(renaming.id, newName);
              setRenaming(null);
            }}
          />
        )}

        {describing && (
          <DescriptionDialog
            currentDescription={describing.description ?? ""}
            name={describing.name}
            onCancel={() => setDescribing(null)}
            onSubmit={(description) => {
              onSetDescription?.(describing.id, description);
              setDescribing(null);
            }}
          />
        )}

        {ticketing && (
          <TicketDialog
            currentTicketURL={ticketing.ticket_url ?? ""}
            name={ticketing.name}
            onCancel={() => setTicketing(null)}
            onSubmit={(ticketURL) => {
              onSetTicketURL?.(ticketing.id, ticketURL);
              setTicketing(null);
            }}
          />
        )}

        {tagging && loadTags && (
          <TagsDialog
            currentTags={tagging.tags ?? []}
            name={tagging.name}
            loadTags={loadTags}
            onCancel={() => setTagging(null)}
            onSubmit={(add, remove) => {
              onEditTags?.(tagging.id, add, remove);
              setTagging(null);
            }}
          />
        )}

        {/* Resize handle */}
        <div
          onMouseDown={handleMouseDown}
          style={{
            position: "absolute",
            top: 0,
            right: -colors.islandGap,
            width: colors.islandGap + 4,
            height: "100%",
            cursor: "col-resize",
            backgroundColor: "transparent",
          }}
        />

        {/* Inline keyframes for spinner */}
        <style>{`@keyframes spin { to { transform: rotate(360deg); } }`}</style>
      </div>
    </ShownPillsContext.Provider>
  );
}
