import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { fetchGlobalConfig } from "./api/configApi";
import {
  createChannel,
  createThread,
  createWorktreeThread,
  deleteChannel,
  deleteThread,
  editChannelTags,
  ensureChannel,
  fetchChannels,
  fetchPlaygroundShares,
  getApiUrl,
  getImageStatus,
  importWorktree,
  initApiUrl,
  isDaemonHealthy,
  listTags,
  rebuildImage,
  renameChannel,
  setChannelDescription,
  setChannelLocked,
  setChannelOrder,
  setChannelTicketURL,
} from "./api/loopApi";
import type { PRStatus } from "./api/pr";
import horizontalLogo from "./assets/logo-horizontal.svg";
import InboxView, { isInboxWindow } from "./components/InboxView";
import { WorkspaceLayout, type WorkspaceLayoutRef } from "./components/layout/WorkspaceLayout";
import { ContainersPanel, type ContainersPanelHandle } from "./components/panels/ContainersPanel";
import { MarkdownFilePanel } from "./components/panels/FilePanel";
import { GlobalSharesPanel } from "./components/panels/GlobalSharesPanel";
import { GlobalTasksPanel } from "./components/panels/GlobalTasksPanel";
import { WorkflowsGlobalPanel, type WorkflowsGlobalPanelHandle } from "./components/panels/WorkflowsGlobalPanel";
import { CommandPalette } from "./components/shared/CommandPalette";
import { DaemonUnavailable } from "./components/shared/DaemonUnavailable";
import { DeletingOverlay } from "./components/shared/DeletingOverlay";
import { ErrorBar } from "./components/shared/ErrorBar";
import { LoopLogo } from "./components/shared/LoopLogo";
import type { OpenPRHandler } from "./components/shared/OpenPRs";
import { Settings } from "./components/shared/Settings";
import { ciPillIds, commentPillIds, conflictPillIds, trustPillIds } from "./components/sidebar/pills";
import { Sidebar } from "./components/sidebar/Sidebar";
import { selectAfterDelete } from "./hooks/selectAfterDelete";
import { useAppPanelState } from "./hooks/useAppPanelState";
import { type ActiveChatState, useChatStateStore } from "./hooks/useChatStateStore";
import { ImageBuildsContext } from "./hooks/useImageBuild";
import { NotificationsContext, useUnreadNotifications } from "./notifications/useNotifications";
import { DEFAULT_FONT_SIZES, ThemeProvider, useTheme } from "./ThemeContext";
import { fonts } from "./theme";
import type { Channel, ChannelAgentConfigData, ChannelUpdatedData, ImageBuildStatusData, ImageUpdateAvailableData, PluginBadge, UpdateStatus, WSEvent } from "./types";
import { useUiBridge } from "./uiBridge/useUiBridge";
import { applyOrder, uploadLegacyOrders } from "./utils/channelOrder";
import type { ChannelPatch } from "./utils/channelUpdate";
import { applyChannelUpdate, applyPluginBadge, applyPR, applyReviewStatus, replayChannelPatches } from "./utils/channelUpdate";
import { logErr } from "./utils/log";
import { parseChannelTarget } from "./utils/messageLinks";
import { storageGet, storageRemove, storageSet } from "./utils/storage";

const LAST_CHANNEL_KEY = "loop-last-channel";
// Whether the channel sidebar is open; it reopens the way it was left.
const SIDEBAR_OPEN_KEY = "loop-sidebar-open";

function getHashChannelId(): string | null {
  const target = parseChannelTarget(window.location.hash);
  if (target) return target.channelId;
  // Restore last selected channel (Electron loses hash on restart), unless
  // it isn't one (an older build could save a token fragment there).
  const last = storageGet(LAST_CHANNEL_KEY);
  if (last && !parseChannelTarget(last)) {
    storageRemove(LAST_CHANNEL_KEY);
    return null;
  }
  return last;
}

// A message link opened as the app's URL (#<channel-id>/<message-id>).
function getHashMessageId(): number | null {
  return parseChannelTarget(window.location.hash)?.messageId ?? null;
}

export default function App() {
  const [desktop, setDesktop] = useState<Record<string, any> | null | undefined>(undefined);
  // Set when startup loading fails, so the window explains why it's empty.
  const [loadError, setLoadError] = useState<{ message: string; running: boolean } | null>(null);

  const load = useCallback(
    () =>
      initApiUrl()
        .then(() => fetchGlobalConfig())
        .then((cfg) => {
          setLoadError(null);
          setDesktop(cfg.content?.desktop ?? null);
        })
        .catch(async (err) => setLoadError({ message: err instanceof Error ? err.message : String(err), running: await isDaemonHealthy() })),
    [],
  );

  useEffect(() => {
    load();
  }, [load]);

  if (loadError !== null) {
    return (
      <ThemeProvider>
        <DaemonUnavailable apiUrl={getApiUrl()} error={loadError.message} running={loadError.running} onRetry={load} />
      </ThemeProvider>
    );
  }

  // Wait for config to load before rendering so we don't flash wrong theme.
  if (desktop === undefined) return null;

  return (
    <ThemeProvider
      initialTheme={desktop?.theme}
      initialFontSizes={desktop?.font_sizes ? { ...DEFAULT_FONT_SIZES, ...desktop.font_sizes } : undefined}
      initialIslands={desktop?.islands ?? true}
      initialHiddenPills={desktop?.hidden_pills}
      initialSendMode={desktop?.send_mode}
    >
      {isInboxWindow() ? <InboxView /> : <AppInner />}
    </ThemeProvider>
  );
}

function AppInner() {
  const { colors } = useTheme();
  const [channels, setChannels] = useState<Channel[]>([]);
  // performance.now() when the fetch behind `channels` started; the chat store
  // trusts agent_running=false only from fetches newer than a run's start.
  const [channelsFetchedAt, setChannelsFetchedAt] = useState<number | undefined>(undefined);
  const channelsFetchedAtRef = useRef(0);
  const [selectedId, setSelectedId] = useState<string | null>(getHashChannelId);
  // The selection now, for a delete to read once the daemon is done with it.
  const selectedIdRef = useRef(selectedId);
  selectedIdRef.current = selectedId;
  const [ready, setReady] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [sidebarOpen, setSidebarOpen] = useState(() => storageGet(SIDEBAR_OPEN_KEY) !== "false");
  useEffect(() => storageSet(SIDEBAR_OPEN_KEY, String(sidebarOpen)), [sidebarOpen]);
  const [mountKey, setMountKey] = useState(0);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const {
    settingsOpen,
    readmeOpen,
    containersOpen,
    tasksOpen,
    workflowsOpen,
    sharesOpen,
    settingsDirPath,
    settingsSection,
    configDirty,
    pendingSelectId,
    setConfigDirty,
    setPendingSelectId,
    togglePanel,
    openConfig,
    openProjectTrust,
    openContainersSettings,
    toggleSettingsKeyboard,
    forceOpenSettings,
    closePanel,
    closeAllPanels,
  } = useAppPanelState();
  const [scrollToMessageId, setScrollToMessageId] = useState<number | null>(getHashMessageId);
  const containersPanelRef = useRef<ContainersPanelHandle | null>(null);
  const workflowsPanelRef = useRef<WorkflowsGlobalPanelHandle | null>(null);
  const [openMemoryFile, setOpenMemoryFile] = useState<string | null>(null);
  const [updateStatus, setUpdateStatus] = useState<UpdateStatus | null>(null);
  const [imageBuildStatus, setImageBuildStatus] = useState<ImageBuildStatusData | null>(null);
  const [imageUpdateAvailable, setImageUpdateAvailable] = useState<ImageUpdateAvailableData | null>(null);
  // Number of playgrounds publicly shared right now — surfaced as a red badge
  // on the sidebar so the user always sees they have public tunnels open.
  const [shareCount, setShareCount] = useState(0);
  const refreshShareCount = useCallback(() => {
    fetchPlaygroundShares()
      .then((sh) => setShareCount(sh.length))
      .catch(() => {
        /* ignore */
      });
  }, []);
  useEffect(() => {
    refreshShareCount();
  }, [refreshShareCount]);

  const layoutRef = useRef<WorkspaceLayoutRef>(null);

  // What Loop and the plugins told the owner, by channel: the sidebar's
  // counts and each layout's bell and drawer.
  const notifications = useUnreadNotifications(ready);
  const [pluginsEpoch, setPluginsEpoch] = useState(0);
  const notificationsState = useMemo(() => ({ unread: notifications.unread, epoch: notifications.epoch, pluginsEpoch }), [notifications.unread, notifications.epoch, pluginsEpoch]);

  // API URL already initialized by parent App component.
  useEffect(() => {
    setReady(true);
  }, []);

  // Seed image build status and update availability from API on mount.
  useEffect(() => {
    if (!ready) return;
    getImageStatus()
      .then((img) => {
        if (img?.status && (img.status.state !== "idle" || img.status.images?.length || img.status.failed?.length)) setImageBuildStatus(img.status);
        if (img?.update_available) setImageUpdateAvailable(img.update_available);
      })
      .catch(logErr("fetching agent-image status"));
  }, [ready]);

  // Sync hash and localStorage with selected channel.
  useEffect(() => {
    window.location.hash = selectedId ? selectedId : "";
    if (selectedId) storageSet(LAST_CHANNEL_KEY, selectedId);
    else storageRemove(LAST_CHANNEL_KEY);
  }, [selectedId]);

  // Cmd+K / Ctrl+K to toggle command palette, Cmd+, for settings, Cmd+E for editor layout.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === "k") {
        e.preventDefault();
        setPaletteOpen((v) => !v);
      }
      if ((e.metaKey || e.ctrlKey) && e.key === ",") {
        e.preventDefault();
        toggleSettingsKeyboard();
      }
      if ((e.metaKey || e.ctrlKey) && e.key === "e") {
        e.preventDefault();
        layoutRef.current?.switchToLayout("Editor");
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  // Listen for Settings menu item from main process.
  useEffect(() => window.loopAPI?.onOpenSettings?.(() => forceOpenSettings()), []);

  // Auto-updater state.
  useEffect(() => {
    window.loopAPI?.getUpdateStatus?.().then(setUpdateStatus);
    return window.loopAPI?.onUpdateStatus?.((status) => setUpdateStatus(status));
  }, []);

  const handleDownloadUpdate = useCallback(async () => {
    try {
      await window.loopAPI?.downloadUpdate?.();
    } catch (e) {
      console.warn("download update failed:", e);
    }
  }, []);

  const handleInstallUpdate = useCallback(() => {
    window.loopAPI?.installUpdate?.();
  }, []);

  const handleRebuildImage = useCallback(async () => {
    try {
      await rebuildImage();
    } catch (e) {
      console.warn("rebuild image failed:", e);
    }
  }, []);

  const imageBuilds = useMemo(() => ({ status: imageBuildStatus, rebuild: rebuildImage, openProjectTrust }), [imageBuildStatus, openProjectTrust]);

  const dmEnsuredRef = useRef(false);
  // Live channel changes (channel.updated, channel.agent_config), kept until a
  // fetch that started after them lands. A fetch in flight when one arrives —
  // selecting a channel fires one — returns a snapshot without it, and would
  // otherwise wipe it until the next poll.
  const channelPatchesRef = useRef<ChannelPatch[]>([]);
  const patchChannel = useCallback((id: string, apply: (c: Channel) => Channel) => {
    channelPatchesRef.current.push({ at: performance.now(), id, apply });
    setChannels((prev) => prev.map((c) => (c.id === id ? apply(c) : c)));
  }, []);

  // Gives each listed row its index as position: a reorder shows at once,
  // and the fetch after it brings the same order from the daemon.
  const applyChannelOrder = useCallback(
    (ids: string[]) => {
      for (const id of ids) patchChannel(id, (c) => applyOrder(c, ids));
    },
    [patchChannel],
  );

  const loadChannels = useCallback(async () => {
    if (!ready) return;
    const startedAt = performance.now();
    try {
      let chs = await fetchChannels();
      // Ensure a DM channel exists (once per session).
      if (!dmEnsuredRef.current) {
        dmEnsuredRef.current = true;
        const hasDm = chs.some((c) => c.name === "dm" && !c.parent_id);
        if (!hasDm) {
          try {
            await createChannel("dm");
            chs = await fetchChannels();
          } catch {
            /* ignore — channel creation might not be configured */
          }
        }
      }
      // A slower, older fetch must not overwrite a newer one's list.
      if (startedAt < channelsFetchedAtRef.current) return;
      channelsFetchedAtRef.current = startedAt;
      const replayed = replayChannelPatches(chs, channelPatchesRef.current, startedAt);
      channelPatchesRef.current = replayed.pending;
      setChannels(replayed.channels);
      setChannelsFetchedAt(startedAt);
    } catch {
      /* will retry on next poll */
    }
  }, [ready]);

  useEffect(() => {
    loadChannels();
    const id = setInterval(loadChannels, 30_000);
    return () => clearInterval(id);
  }, [loadChannels]);

  const onAppEvent = useCallback(
    (event: WSEvent) => {
      if (event.type === "channel.created") {
        loadChannels();
        return;
      }
      if (event.type === "channel.deleted") {
        if (event.channel_id === selectedId) {
          setSelectedId(null);
        }
        loadChannels();
        return;
      }
      if (event.type === "channel.updated") {
        const d = event.data as ChannelUpdatedData;
        patchChannel(d.channel_id, (c) => applyChannelUpdate(c, d));
        return;
      }
      if (event.type === "channels.reordered") {
        applyChannelOrder((event.data as { order: string[] }).order);
        return;
      }
      if (event.type === "review.status") {
        const d = event.data as { status: string };
        patchChannel(event.channel_id, (c) => applyReviewStatus(c, d.status, event.timestamp));
        return;
      }
      if (event.type === "notifications.changed") {
        notifications.refetch();
        return;
      }
      if (event.type === "plugins.changed") {
        setPluginsEpoch((n) => n + 1);
        return;
      }
      if (event.type === "channel.pr") {
        const d = event.data as PRStatus;
        patchChannel(event.channel_id, (c) => applyPR(c, d));
        return;
      }
      if (event.type === "plugin.badge") {
        const d = event.data as PluginBadge;
        patchChannel(event.channel_id, (c) => applyPluginBadge(c, d));
        return;
      }
      if (event.type === "channel.agent_config") {
        const d = event.data as ChannelAgentConfigData;
        patchChannel(event.channel_id, (c) => ({ ...c, model_override: d.model_override, effort_override: d.effort_override }));
        return;
      }
      if (event.type === "image.build_status") {
        setImageBuildStatus(event.data as ImageBuildStatusData);
        return;
      }
      if (event.type === "image.update_available") {
        const data = event.data as ImageUpdateAvailableData;
        // An empty latest_version means the update is no longer pending —
        // usually because the rebuild that installed it just finished.
        setImageUpdateAvailable(data.latest_version ? data : null);
        return;
      }
      if (event.type.startsWith("container.")) {
        containersPanelRef.current?.handleContainerEvent(event);
        return;
      }
      if (event.type.startsWith("workflow.")) {
        workflowsPanelRef.current?.handleWorkflowEvent(event);
        return;
      }
      if (event.type === "playground.update" && (event.data as { kind?: string })?.kind === "share") {
        refreshShareCount();
        return;
      }
    },
    [selectedId, loadChannels, patchChannel, applyChannelOrder, refreshShareCount, notifications.refetch],
  );

  // Single app-level WS that subscribes to the selected channel + all running
  // channels. Replaces the previous dual-WS approach (one in App, one in
  // WorkspaceLayout). Chat state is persisted in the store across switches.
  const {
    getState,
    saveState,
    isRunningMapRef,
    unreadIdsRef,
    pillsRef,
    unreadCount,
    markRead,
    markAllRead,
    registerReviewView,
    clearAskUserPill,
    clearPlanPill,
    syncPill,
    subscribeChatEvents,
    subscribeChannelEvents,
    wsOpens,
  } = useChatStateStore({
    channels,
    channelsFetchedAt,
    selectedId,
    onAppEvent,
  });

  const handleChatStateUnmount = useCallback((channelId: string, state: ActiveChatState) => saveState(channelId, state), [saveState]);

  // Update window title based on selected channel/thread.
  useEffect(() => {
    if (!selectedId) {
      document.title = "Loop";
      return;
    }
    const selected = channels.find((c) => c.id === selectedId);
    if (!selected) {
      document.title = "Loop";
      return;
    }
    if (selected.parent_id) {
      const parent = channels.find((c) => c.id === selected.parent_id);
      document.title = parent ? `${parent.name} › ${selected.name} — Loop` : `${selected.name} — Loop`;
    } else {
      document.title = `${selected.name} — Loop`;
    }
  }, [selectedId, channels]);

  const doSelect = useCallback(
    (id: string | null, keepPanels = false) => {
      setScrollToMessageId(null);
      if (!keepPanels) closeAllPanels();
      if (id) {
        markRead(id);
        // Refresh channels so the opened channel's agent_running (which seeds the
        // Stop button) is current — its run may have started while we weren't
        // subscribed (e.g. a freshly-created worktree thread). Fire-and-forget.
        loadChannels();
      }
      setSelectedId((prev) => {
        if (id !== null && id === prev) {
          setMountKey((k) => k + 1);
        }
        return id;
      });
    },
    [markRead, closeAllPanels, loadChannels],
  );

  const handleSelect = useCallback(
    (id: string | null) => {
      if (configDirty && settingsOpen) {
        setPendingSelectId(id);
        return;
      }
      doSelect(id);
    },
    [configDirty, settingsOpen, doSelect],
  );

  // UI commands (loop ui:run) drive this window: select_channel opens any
  // channel, thread or worktree thread by id, fetching the list first when
  // it's new.
  const channelsRef = useRef(channels);
  channelsRef.current = channels;
  const channelExists = useCallback(
    async (id: string) => {
      if (channelsRef.current.some((c) => c.id === id)) return true;
      const chs = await fetchChannels();
      if (!chs.some((c) => c.id === id)) return false;
      await loadChannels();
      return true;
    },
    [loadChannels],
  );
  const uiSelectChannel = useCallback(
    async (id: string) => {
      if (!(await channelExists(id))) throw new Error(`no channel ${id}`);
      handleSelect(id);
    },
    [channelExists, handleSelect],
  );

  // Auto-select DM channel if nothing is selected on first load. It keeps any
  // panel open: the channels can arrive after the user has opened Settings.
  const autoSelectedRef = useRef(false);
  useEffect(() => {
    if (autoSelectedRef.current || selectedId || getHashChannelId()) return;
    const dm = channels.find((c) => c.name === "dm" && !c.parent_id);
    if (dm) {
      autoSelectedRef.current = true;
      doSelect(dm.id, true);
    }
  }, [channels, selectedId, doSelect]);

  const handleSelectMessage = useCallback((channelId: string, messageId: number) => {
    setScrollToMessageId(messageId);
    setSelectedId((prev) => {
      if (prev === channelId) {
        // Already on this channel — force re-mount so ChatView picks up the scrollToMessageId.
        setMountKey((k) => k + 1);
      }
      return channelId;
    });
  }, []);

  // A ui_run show_message step waits here for the chat to scroll to its
  // message, or to find it isn't there.
  const showMessageWaitRef = useRef<((found: boolean) => void) | null>(null);
  const uiShowMessage = useCallback(
    (channelId: string, messageId: number) =>
      new Promise<boolean>((resolve) => {
        showMessageWaitRef.current?.(false);
        showMessageWaitRef.current = resolve;
        // The step runs in the open channel, so the chat scrolls where it is,
        // without remounting the layout as a message link does.
        if (channelId === selectedId) setScrollToMessageId(messageId);
        else handleSelectMessage(channelId, messageId);
      }),
    [selectedId, handleSelectMessage],
  );
  const handleScrollComplete = useCallback((found: boolean) => {
    setScrollToMessageId(null);
    showMessageWaitRef.current?.(found);
    showMessageWaitRef.current = null;
  }, []);
  useUiBridge(selectedId, uiSelectChannel, uiShowMessage);

  // Opens a channel, or a message in it: "<channel-id>[/<message-id>]" from
  // the hash or a loop://channel/ deep link.
  const openChannelTarget = useCallback(
    async (raw: string) => {
      const target = parseChannelTarget(raw);
      if (!target) return;
      // Selecting a channel moves the hash too, which lands here.
      if (target.messageId === null && target.channelId === selectedId) return;
      let exists: boolean;
      try {
        exists = await channelExists(target.channelId);
      } catch (err) {
        setError(err instanceof Error ? err.message : "Failed to open the channel");
        return;
      }
      if (!exists) {
        setError("That channel or thread doesn't exist anymore.");
        // Stay where we are, with the hash saying so.
        window.history.replaceState(null, "", `#${selectedId ?? ""}`);
        return;
      }
      if (target.messageId === null) {
        setSelectedId(target.channelId);
        return;
      }
      handleSelectMessage(target.channelId, target.messageId);
      // Back to the plain channel hash, so opening the same link again is a
      // change the browser reports.
      window.history.replaceState(null, "", `#${target.channelId}`);
    },
    [selectedId, channelExists, handleSelectMessage],
  );

  // Handle back/forward navigation, and message links followed in the chat.
  useEffect(() => {
    const onHashChange = () => {
      if (window.location.hash.length > 1) openChannelTarget(window.location.hash);
      else setSelectedId(getHashChannelId());
    };
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, [openChannelTarget]);

  // Handle deep link from protocol URL (loop://channel/<id>[/<message-id>]).
  useEffect(() => window.loopAPI?.onNavigateChannel?.(openChannelTarget), [openChannelTarget]);

  const handleSelectMemoryFile = useCallback((filePath: string) => {
    setOpenMemoryFile(filePath);
    // Switch to a layout that has a memory pane.
    layoutRef.current?.switchToLayout("Memory");
  }, []);

  const handleOpenDirectory = useCallback(
    async (dirPath: string) => {
      setError(null);
      try {
        // Run onboard:local to set up .mcp.json, .loop/config.json, templates
        const result = await window.loopAPI?.onboardLocal?.(dirPath);
        if (result && !result.ok) {
          console.warn("onboard:local failed:", result.error);
        }
        const channel = await ensureChannel(dirPath);
        await loadChannels();
        handleSelect(channel.id);
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to open directory";
        setError(message);
        console.error("open directory failed:", err);
      }
    },
    [loadChannels, handleSelect],
  );

  const handleCreateChannel = useCallback(
    async (name: string) => {
      setError(null);
      try {
        const channelId = await createChannel(name);
        await loadChannels();
        handleSelect(channelId);
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to create channel";
        setError(message);
        console.error("create channel failed:", err);
      }
    },
    [loadChannels, handleSelect],
  );

  const handleCreateThread = useCallback(
    async (parentId: string, name: string) => {
      setError(null);
      try {
        const threadId = await createThread(parentId, name);
        await loadChannels();
        handleSelect(threadId);
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to create thread";
        setError(message);
        console.error("create thread failed:", err);
      }
    },
    [loadChannels, handleSelect],
  );

  const handleCreateWorktree = useCallback(
    async (channelId: string, branch: string) => {
      setError(null);
      try {
        const { threadId } = await createWorktreeThread(channelId, branch);
        await loadChannels();
        handleSelect(threadId);
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to create worktree";
        setError(message);
        console.error("create worktree failed:", err);
      }
    },
    [loadChannels, handleSelect],
  );

  // A PR's worktree thread when there is one, else its worktree imported,
  // else a new worktree checked out on its branch.
  const handleOpenPR = useCallback<OpenPRHandler>(
    async (channelId, pr, existing) => {
      if (existing?.thread_id) {
        handleSelect(existing.thread_id);
        return;
      }
      setError(null);
      try {
        const { threadId } = existing ? await importWorktree(channelId, existing.path) : await createWorktreeThread(channelId, pr.base_ref, undefined, pr.number);
        await loadChannels();
        handleSelect(threadId);
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to open the PR in a worktree";
        setError(message);
        console.error("open PR worktree failed:", err);
      }
    },
    [loadChannels, handleSelect],
  );

  const handleImportWorktree = useCallback(
    async (channelId: string, worktreePath: string) => {
      setError(null);
      try {
        const { threadId } = await importWorktree(channelId, worktreePath);
        await loadChannels();
        handleSelect(threadId);
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to import worktree";
        setError(message);
        console.error("import worktree failed:", err);
      }
    },
    [loadChannels, handleSelect],
  );

  // The message over the workspace while a delete runs, null when none does.
  const [deleting, setDeleting] = useState<string | null>(null);

  const handleDelete = useCallback(
    async (id: string) => {
      setError(null);
      const ch = channels.find((c) => c.id === id);
      setDeleting(`Deleting ${ch?.parent_id ? "thread" : "channel"} ${ch?.name ?? ""}…`);
      try {
        if (ch && ch.parent_id) {
          await deleteThread(id);
        } else {
          await deleteChannel(id);
        }
        await loadChannels();
        const next = selectAfterDelete(selectedIdRef.current, [id], channels);
        if (next !== undefined) handleSelect(next);
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to delete";
        setError(message);
        console.error("delete failed:", err);
      } finally {
        setDeleting(null);
      }
    },
    [channels, loadChannels, handleSelect],
  );

  const handleRename = useCallback(
    async (id: string, newName: string) => {
      setError(null);
      try {
        await renameChannel(id, newName);
        await loadChannels();
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to rename";
        setError(message);
        console.error("rename failed:", err);
      }
    },
    [loadChannels],
  );

  const handleSetDescription = useCallback(async (id: string, description: string) => {
    setError(null);
    try {
      // The channel.updated event brings the new description to every row.
      await setChannelDescription(id, description);
    } catch (err) {
      const message = err instanceof Error ? err.message : "Failed to set description";
      setError(message);
      console.error("set description failed:", err);
    }
  }, []);

  const handleSetTicketURL = useCallback(async (id: string, ticketURL: string) => {
    setError(null);
    try {
      // The channel.updated event brings the new ticket URL to every row.
      await setChannelTicketURL(id, ticketURL);
    } catch (err) {
      const message = err instanceof Error ? err.message : "Failed to set ticket";
      setError(message);
      console.error("set ticket failed:", err);
    }
  }, []);

  const handleEditTags = useCallback(async (id: string, add: string[], remove: string[]) => {
    setError(null);
    try {
      // The channel.updated event brings the new tags to every row.
      await editChannelTags(id, add, remove);
    } catch (err) {
      const message = err instanceof Error ? err.message : "Failed to edit tags";
      setError(message);
      console.error("edit tags failed:", err);
    }
  }, []);

  const handleSetLocked = useCallback(
    async (id: string, locked: boolean) => {
      setError(null);
      try {
        await setChannelLocked(id, locked);
        await loadChannels();
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to update lock";
        setError(message);
        console.error("set locked failed:", err);
      }
    },
    [loadChannels],
  );

  const handleReorder = useCallback(
    async (parentId: string, ids: string[]) => {
      setError(null);
      applyChannelOrder(ids);
      try {
        await setChannelOrder(parentId, ids);
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to save the order";
        setError(message);
        console.error("reorder failed:", err);
        // Back to the order the daemon has.
        await loadChannels();
      }
    },
    [applyChannelOrder, loadChannels],
  );

  // The first channel list sends the order older versions of the app kept in
  // localStorage to the daemon, once.
  const legacyOrderSentRef = useRef(false);
  useEffect(() => {
    if (legacyOrderSentRef.current || channels.length === 0) return;
    legacyOrderSentRef.current = true;
    uploadLegacyOrders(channels, setChannelOrder)
      .then((sent) => sent.forEach((ids) => applyChannelOrder(ids)))
      .catch((err) => console.warn("saving the sidebar order failed:", err));
  }, [channels, applyChannelOrder]);

  const handleDeleteBatch = useCallback(
    async (ids: string[]) => {
      setError(null);
      setDeleting(`Deleting ${ids.length} ${ids.length === 1 ? "channel" : "channels"}…`);
      const deleted: string[] = [];
      try {
        for (const id of ids) {
          const ch = channels.find((c) => c.id === id);
          if (ch && ch.parent_id) {
            await deleteThread(id);
          } else {
            await deleteChannel(id);
          }
          deleted.push(id);
        }
        await loadChannels();
      } catch (err) {
        const message = err instanceof Error ? err.message : "Failed to delete";
        setError(message);
        console.error("batch delete failed:", err);
      } finally {
        setDeleting(null);
      }
      const next = selectAfterDelete(selectedIdRef.current, deleted, channels);
      if (next !== undefined) handleSelect(next);
    },
    [channels, loadChannels, handleSelect],
  );

  useEffect(() => {
    syncPill("trust", trustPillIds(channels));
  }, [channels, syncPill]);

  useEffect(() => {
    syncPill("ci", ciPillIds(channels));
    syncPill("conflict", conflictPillIds(channels));
    syncPill("comment", commentPillIds(channels));
  }, [channels, syncPill]);

  const selectedChannel = channels.find((c) => c.id === selectedId);
  const selectedDirPath = selectedChannel?.dir_path || "";
  // Settings → Project trusts a worktree chain's root checkout.
  const trustDirPath = selectedChannel ? selectedChannel.root_dir_path || selectedChannel.dir_path : "";
  const reviewProjectTrust = useCallback(() => {
    if (trustDirPath) openProjectTrust(trustDirPath);
  }, [trustDirPath, openProjectTrust]);
  const selectedBranch = selectedChannel?.branch || "";

  // Derive channel ID/object for Settings when opened from a channel's config button.
  const settingsChannel = settingsDirPath ? (channels.find((c) => c.dir_path === settingsDirPath && !c.parent_id) ?? null) : null;
  const settingsChannelId = settingsChannel?.id ?? null;

  return (
    <NotificationsContext.Provider value={notificationsState}>
      <ImageBuildsContext.Provider value={imageBuilds}>
        <div
          style={{
            display: "flex",
            height: "100vh",
            backgroundColor: colors.canvas,
            color: colors.text,
            fontFamily: fonts.sans,
            position: "relative",
            padding: colors.islandGap,
            gap: colors.islandGap,
          }}
        >
          {/* Branding — always pinned to top-right corner */}
          <img
            src={horizontalLogo}
            alt="Loop"
            width={52}
            style={{
              position: "absolute",
              top: 12,
              right: 12,
              zIndex: 10,
              pointerEvents: "none",
              WebkitAppRegion: "drag",
            }}
          />
          <Sidebar
            channels={channels}
            selectedId={selectedId}
            collapsed={!sidebarOpen}
            onSelect={handleSelect}
            onOpenDirectory={handleOpenDirectory}
            onCreateChannel={handleCreateChannel}
            onCreateThread={handleCreateThread}
            onCreateWorktree={handleCreateWorktree}
            onOpenPR={handleOpenPR}
            onImportWorktree={handleImportWorktree}
            onDeleteThread={handleDelete}
            onRenameThread={handleRename}
            onSetDescription={handleSetDescription}
            onSetTicketURL={handleSetTicketURL}
            onEditTags={handleEditTags}
            loadTags={listTags}
            onSetLocked={handleSetLocked}
            onReorder={handleReorder}
            onDeleteBatch={handleDeleteBatch}
            onOpenSettings={() => togglePanel("settings")}
            onOpenConfig={openConfig}
            onOpenReadme={() => togglePanel("readme")}
            onOpenContainers={() => togglePanel("containers")}
            onOpenTasks={() => togglePanel("tasks")}
            onOpenWorkflows={() => togglePanel("workflows")}
            onOpenShares={() => togglePanel("shares")}
            shareCount={shareCount}
            updateStatus={updateStatus}
            onDownloadUpdate={handleDownloadUpdate}
            onInstallUpdate={handleInstallUpdate}
            isRunningMapRef={isRunningMapRef}
            unreadIdsRef={unreadIdsRef}
            pillsRef={pillsRef}
            unreadCount={unreadCount}
            onMarkAllRead={markAllRead}
            imageBuildStatus={imageBuildStatus}
            imageUpdateAvailable={imageUpdateAvailable}
            onRebuildImage={handleRebuildImage}
            onToggleSidebar={() => setSidebarOpen((v) => !v)}
          />
          {selectedId && selectedChannel ? (
            <>
              <WorkspaceLayout
                ref={layoutRef}
                key={`layout-${selectedId}-${mountKey}`}
                channelId={selectedId}
                channel={selectedChannel}
                onReviewProjectTrust={reviewProjectTrust}
                onFreeDockerSpace={openContainersSettings}
                sidebarOpen={sidebarOpen}
                style={readmeOpen || settingsOpen || containersOpen || tasksOpen || workflowsOpen || sharesOpen ? { display: "none" } : undefined}
                onToggleSidebar={() => setSidebarOpen((v) => !v)}
                onOpenPalette={() => setPaletteOpen(true)}
                scrollToMessageId={scrollToMessageId}
                onScrollComplete={handleScrollComplete}
                openMemoryFile={openMemoryFile}
                onOpenMemoryFileComplete={() => setOpenMemoryFile(null)}
                onStatusChange={loadChannels}
                error={error}
                onDismissError={() => setError(null)}
                parentIsWorktree={!!(selectedChannel.parent_id && channels.find((c) => c.id === selectedChannel.parent_id)?.worktree)}
                onCreateWorktree={handleCreateWorktree}
                onOpenPR={handleOpenPR}
                onImportWorktree={handleImportWorktree}
                onSelectThread={handleSelect}
                initialChatState={getState(selectedId)}
                onChatStateUnmount={handleChatStateUnmount}
                getChatState={getState}
                subscribeChatEvents={subscribeChatEvents}
                subscribeChannelEvents={subscribeChannelEvents}
                wsOpens={wsOpens}
                registerReviewView={registerReviewView}
                clearAskUserPill={clearAskUserPill}
                clearPlanPill={clearPlanPill}
              />
              {readmeOpen && (
                <MarkdownFilePanel
                  dirPath={selectedDirPath}
                  branch={selectedBranch}
                  channel={selectedChannel}
                  maximized
                  sidebarOpen={sidebarOpen}
                  onToggleSidebar={() => setSidebarOpen((v) => !v)}
                  onOpenPalette={() => setPaletteOpen(true)}
                  onClose={() => closePanel("readme")}
                />
              )}
              {containersOpen && (
                <ContainersPanel
                  ref={containersPanelRef}
                  channel={selectedChannel}
                  sidebarOpen={sidebarOpen}
                  onToggleSidebar={() => setSidebarOpen((v) => !v)}
                  onOpenPalette={() => setPaletteOpen(true)}
                  onClose={() => closePanel("containers")}
                  channels={channels}
                  onSelectChannel={(id) => {
                    closePanel("containers");
                    handleSelect(id);
                  }}
                />
              )}
              {tasksOpen && (
                <GlobalTasksPanel
                  channel={selectedChannel}
                  sidebarOpen={sidebarOpen}
                  onToggleSidebar={() => setSidebarOpen((v) => !v)}
                  onOpenPalette={() => setPaletteOpen(true)}
                  onClose={() => closePanel("tasks")}
                  onSelectChannel={(id) => {
                    closePanel("tasks");
                    handleSelect(id);
                  }}
                />
              )}
              {workflowsOpen && (
                <WorkflowsGlobalPanel
                  ref={workflowsPanelRef}
                  channel={selectedChannel}
                  sidebarOpen={sidebarOpen}
                  onOpenPalette={() => setPaletteOpen(true)}
                  onClose={() => closePanel("workflows")}
                  onSelectChannel={(id) => {
                    closePanel("workflows");
                    handleSelect(id);
                  }}
                />
              )}
              {sharesOpen && <GlobalSharesPanel channel={selectedChannel} sidebarOpen={sidebarOpen} onOpenPalette={() => setPaletteOpen(true)} onClose={() => closePanel("shares")} />}
            </>
          ) : (
            <>
              {settingsOpen ? null : containersOpen ? (
                <ContainersPanel
                  ref={containersPanelRef}
                  sidebarOpen={sidebarOpen}
                  onToggleSidebar={() => setSidebarOpen((v) => !v)}
                  onOpenPalette={() => setPaletteOpen(true)}
                  onClose={() => closePanel("containers")}
                  channels={channels}
                  onSelectChannel={(id) => {
                    closePanel("containers");
                    handleSelect(id);
                  }}
                />
              ) : tasksOpen ? (
                <GlobalTasksPanel
                  sidebarOpen={sidebarOpen}
                  onToggleSidebar={() => setSidebarOpen((v) => !v)}
                  onOpenPalette={() => setPaletteOpen(true)}
                  onClose={() => closePanel("tasks")}
                  onSelectChannel={(id) => {
                    closePanel("tasks");
                    handleSelect(id);
                  }}
                />
              ) : workflowsOpen ? (
                <WorkflowsGlobalPanel
                  ref={workflowsPanelRef}
                  sidebarOpen={sidebarOpen}
                  onOpenPalette={() => setPaletteOpen(true)}
                  onClose={() => closePanel("workflows")}
                  onSelectChannel={(id) => {
                    closePanel("workflows");
                    handleSelect(id);
                  }}
                />
              ) : sharesOpen ? (
                <GlobalSharesPanel sidebarOpen={sidebarOpen} onOpenPalette={() => setPaletteOpen(true)} onClose={() => closePanel("shares")} />
              ) : (
                <div style={{ flex: 1, display: "flex", flexDirection: "column" }}>
                  {error && <ErrorBar message={error} onDismiss={() => setError(null)} />}
                  <div style={{ flex: 1, display: "flex", alignItems: "center", justifyContent: "center" }}>
                    <LoopLogo />
                  </div>
                </div>
              )}
            </>
          )}
          {deleting && <DeletingOverlay message={deleting} />}
          {/* Outside the branches above so a channel arriving after load doesn't remount it and drop unsaved edits */}
          {settingsOpen && (
            <Settings
              open={settingsOpen}
              projectDirPath={settingsDirPath}
              channelId={settingsChannelId}
              channel={settingsChannel || selectedChannel}
              sidebarOpen={sidebarOpen}
              onToggleSidebar={() => setSidebarOpen((v) => !v)}
              onOpenPalette={() => setPaletteOpen(true)}
              onClose={() => closePanel("settings")}
              onDaemonRestarted={loadChannels}
              imageBuildStatus={imageBuildStatus}
              imageUpdateAvailable={imageUpdateAvailable}
              onRebuildImage={handleRebuildImage}
              onConfigDirtyChange={setConfigDirty}
              initialSection={settingsSection}
              onProjectTrusted={loadChannels}
            />
          )}
          <CommandPalette
            channels={channels}
            selectedChannelId={selectedId}
            open={paletteOpen}
            onClose={() => setPaletteOpen(false)}
            onSelect={handleSelect}
            onSelectMessage={handleSelectMessage}
            onSelectMemoryFile={handleSelectMemoryFile}
          />

          {/* Unsaved config changes — confirm channel switch */}
          {pendingSelectId !== null && (
            <div
              style={{ position: "fixed", inset: 0, zIndex: 9999, display: "flex", alignItems: "center", justifyContent: "center", backgroundColor: "rgba(0,0,0,0.5)" }}
              onClick={() => setPendingSelectId(null)}
            >
              <div style={{ backgroundColor: colors.surface, borderRadius: 12, padding: "20px 24px", maxWidth: 360, boxShadow: "0 8px 32px rgba(0,0,0,0.3)" }} onClick={(e) => e.stopPropagation()}>
                <div style={{ fontSize: 14, fontWeight: 600, color: colors.text, marginBottom: 8 }}>Unsaved Changes</div>
                <div style={{ fontSize: 13, color: colors.textDim, marginBottom: 16, lineHeight: 1.5 }}>You have unsaved config changes. Discard them and switch channels?</div>
                <div style={{ display: "flex", gap: 8, justifyContent: "flex-end" }}>
                  <button
                    onClick={() => setPendingSelectId(null)}
                    style={{
                      padding: "6px 14px",
                      backgroundColor: "transparent",
                      border: `1px solid ${colors.border}`,
                      borderRadius: 6,
                      color: colors.text,
                      fontSize: 12,
                      cursor: "pointer",
                      fontFamily: "inherit",
                    }}
                  >
                    Cancel
                  </button>
                  <button
                    onClick={() => {
                      const id = pendingSelectId;
                      setPendingSelectId(null);
                      doSelect(id);
                    }}
                    style={{
                      padding: "6px 14px",
                      backgroundColor: colors.error,
                      border: "none",
                      borderRadius: 6,
                      color: colors.white,
                      fontSize: 12,
                      fontWeight: 500,
                      cursor: "pointer",
                      fontFamily: "inherit",
                    }}
                  >
                    Discard & Switch
                  </button>
                </div>
              </div>
            </div>
          )}
        </div>
      </ImageBuildsContext.Provider>
    </NotificationsContext.Provider>
  );
}
