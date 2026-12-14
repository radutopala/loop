import { useCallback, useEffect, useRef, useState } from "react";
import { type BuiltinKind, restoreBuiltins } from "../../api/builtins";
import { ConfigChangedError, type ConfigResponse, type ConfigSchema, fetchConfigSchema, fetchGlobalConfig, fetchProjectConfig, saveGlobalConfig, saveProjectConfig } from "../../api/configApi";
import { getImageStatus, getReclaimable, reclaimDockerSpace } from "../../api/loopApi";
import { PLUGINS_CHANGED } from "../../api/plugins";
import { DEFAULT_FONT_SIZES, useTheme } from "../../ThemeContext";
import type { ColorPalette } from "../../theme";
import { fonts } from "../../theme";
import type { Channel, DaemonInfo, DockerReclaimable, DockerReclaimResult, ImageBuildStatusData, ImageStatusResponse, ImageUpdateAvailableData } from "../../types";
import { formatBytes } from "../../utils/formatBytes";
import { logErr } from "../../utils/log";
import { ChannelHeaderInfo } from "../layout/ChannelHeaderInfo";
import { BackupBar } from "./BackupBar";
import { ConfigForm, type ConfigFormHandle, getSections } from "./ConfigForm";
import { ConfigHistory } from "./ConfigHistory";
import { GlobalPluginsSection, ProjectPluginsSection } from "./PluginsSection";
import { ProjectTrustNotice } from "./ProjectTrustNotice";
import { type SettingsKeyMatch, searchSettings } from "./settingsSearch";

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;

// reclaimRows lists, by source, what reclaiming Docker space would free; the
// unused images row is the opt-in one, and a volume row's bytes are null
// until the volumes are sized.
export function reclaimRows(e: DockerReclaimable): { label: string; bytes: number | null; optIn?: boolean }[] {
  const volumeBytes = (n: number) => (e.volumes_sized ? n : null);
  return [
    { label: "Build cache", bytes: e.build_cache },
    { label: "Dangling images", bytes: e.dangling_images },
    { label: "Unused anonymous volumes", bytes: volumeBytes(e.anonymous_volumes) },
    { label: `Deleted channels' Chrome profiles (${plural(e.orphan_volume_names.length, "volume")})`, bytes: volumeBytes(e.orphan_volumes) },
    { label: `Unused images (${plural(e.unused_image_tags.length, "tag")})`, bytes: e.unused_images, optIn: true },
  ];
}

// reclaimSummary tells what reclaiming Docker space freed, by source.
export function reclaimSummary(r: DockerReclaimResult): string {
  const parts = [
    ["build cache", r.build_cache_reclaimed],
    ["dangling images", r.images_reclaimed],
    ["unused images", r.unused_images_reclaimed],
    ["anonymous volumes", r.volumes_reclaimed],
  ] as const;
  const freed = parts.filter(([, n]) => n > 0).map(([label, n]) => `${label} ${formatBytes(n)}`);
  if (r.orphan_volumes_removed > 0) freed.push(`${plural(r.orphan_volumes_removed, "Chrome profile")} of deleted channels removed`);
  return `Reclaimed ${formatBytes(r.total_reclaimed)}${freed.length ? ` — ${freed.join(", ")}` : ""}.`;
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

interface SettingsProps {
  open: boolean;
  projectDirPath?: string | null;
  channelId?: string | null;
  channel?: Channel;
  sidebarOpen?: boolean;
  onToggleSidebar?: () => void;
  onOpenPalette?: () => void;
  onClose: () => void;
  onDaemonRestarted?: () => void;
  imageBuildStatus?: ImageBuildStatusData | null;
  imageUpdateAvailable?: ImageUpdateAvailableData | null;
  onRebuildImage?: () => void;
  onConfigDirtyChange?: (dirty: boolean) => void;
  /** The section to open on; Desktop when unset. */
  initialSection?: string | null;
  /** Called after the owner trusts the project config. */
  onProjectTrusted?: () => void;
}

/** Runs fn after everything already queued on queue, and queues it. fn
 *  must not reject, or nothing queued after it runs. */
function queued<T>(queue: { current: Promise<unknown> }, fn: () => Promise<T>): Promise<T> {
  const run = queue.current.then(fn);
  queue.current = run;
  return run;
}

export function Settings({
  open,
  projectDirPath,
  channelId,
  channel,
  sidebarOpen,
  onOpenPalette,
  onClose,
  onDaemonRestarted,
  imageBuildStatus,
  imageUpdateAvailable,
  onRebuildImage,
  onConfigDirtyChange,
  initialSection,
  onProjectTrusted,
}: SettingsProps) {
  const { colors, setThemeName, setFontSizes, setIslands, setHiddenPills, setSendMode } = useTheme();
  const [daemonInfo, setDaemonInfo] = useState<DaemonInfo | null>(null);
  const [restarting, setRestarting] = useState(false);
  const [schema, setSchema] = useState<ConfigSchema | null>(null);
  const [globalConfig, setGlobalConfig] = useState<ConfigResponse | null>(null);
  const [projectConfig, setProjectConfig] = useState<ConfigResponse | null>(null);
  const [projectConfigError, setProjectConfigError] = useState<string | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [imageStatus, setImageStatus] = useState<ImageStatusResponse | null>(null);
  const [globalDirty, setGlobalDirty] = useState(false);
  const [projectDirty, setProjectDirty] = useState(false);
  const configDirty = globalDirty || projectDirty;
  const [showDirtyModal, setShowDirtyModal] = useState(false);
  const [saving, setSaving] = useState(false);
  const [activeSection, setActiveSection] = useState(initialSection ?? "Desktop");
  // Scope per-kind so an in-flight "Restore Workflows" can't bleed into the
  // Shortcuts bar (or vice versa) when the user switches tabs mid-flight.
  // A single shared `restoring`/`restoreMsg` would render the Shortcuts bar
  // as "Restoring…" while the Workflows POST is still in flight.
  const [restoringByKind, setRestoringByKind] = useState<Record<BuiltinKind, boolean>>({ workflows: false, shortcuts: false });
  const [restoreMsgByKind, setRestoreMsgByKind] = useState<Record<BuiltinKind, string | null>>({ workflows: null, shortcuts: null });
  const [reclaiming, setReclaiming] = useState(false);
  const [reclaimMsg, setReclaimMsg] = useState<string | null>(null);
  const [navQuery, setNavQuery] = useState("");
  // The field a search result jumps to once its section renders.
  const [jumpKey, setJumpKey] = useState<string | null>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const globalFormRef = useRef<ConfigFormHandle>(null);
  const projectFormRef = useRef<ConfigFormHandle>(null);

  // handleRestoreBuiltins awaits two async calls before consulting globalDirty
  // and would otherwise capture the value at click time. If the user starts
  // typing in the form during the ~1–2s POST + refetch window, their unsaved
  // edits would be silently overwritten by setGlobalConfig(fresh). Reading
  // through a ref instead always sees the current value.
  const globalDirtyRef = useRef(globalDirty);
  useEffect(() => {
    globalDirtyRef.current = globalDirty;
  }, [globalDirty]);

  // The hash of the file each scope's forms were loaded from, sent with a
  // save so it can't overwrite a change made since. A save's own result
  // moves it on, and saves run one at a time per scope so an auto-save
  // right after another doesn't send the hash the first one replaced.
  const globalHashRef = useRef<string | undefined>(undefined);
  const projectHashRef = useRef<string | undefined>(undefined);
  useEffect(() => {
    globalHashRef.current = globalConfig?.hash;
  }, [globalConfig]);
  useEffect(() => {
    projectHashRef.current = projectConfig?.hash;
  }, [projectConfig]);
  const globalQueueRef = useRef<Promise<unknown>>(Promise.resolve());
  const projectQueueRef = useRef<Promise<unknown>>(Promise.resolve());

  useEffect(() => {
    onConfigDirtyChange?.(configDirty);
  }, [configDirty, onConfigDirtyChange]);

  // Reset the restore-builtins toast when the user navigates away.
  useEffect(() => {
    setRestoreMsgByKind({ workflows: null, shortcuts: null });
    setReclaimMsg(null);
  }, [activeSection]);

  // Build section groups for sidebar nav.
  const HARDCODED_GLOBAL = ["Daemon", "Docker Image", "Containers"];
  const globalSchemaSections = getSections(schema, true);
  const projectSchemaSections = projectDirPath ? getSections(schema, false) : [];
  const globalNav = [...HARDCODED_GLOBAL.map((n) => ({ id: n, name: n })), ...globalSchemaSections.map((n) => ({ id: n, name: n }))];
  if (globalConfig) globalNav.push({ id: "__global_json__", name: "JSON" }, { id: "__global_history__", name: "History" });
  const projectNav = projectSchemaSections.map((n) => ({ id: `__proj_${n}`, name: n }));
  if (projectSchemaSections.length > 0) {
    if (channelId) projectNav.push({ id: "__project_plugins__", name: "Plugins" });
    projectNav.push({ id: "__project_json__", name: "JSON" }, { id: "__project_history__", name: "History" });
  }
  const globalHits = searchSettings(
    schema,
    true,
    globalNav.map((n) => n.name),
    navQuery,
  );
  const projectHits = searchSettings(
    schema,
    false,
    projectNav.map((n) => n.name),
    navQuery,
  );
  const visibleGlobalNav = globalHits ? globalNav.filter((n) => globalHits.has(n.name)) : globalNav;
  const visibleProjectNav = projectHits ? projectNav.filter((n) => projectHits.has(n.name)) : projectNav;

  const openSearchHit = (section: string, field: string | null) => {
    setActiveSection(section);
    setJumpKey(field);
  };

  // Scroll to and flash the field a search result points at.
  useEffect(() => {
    if (!jumpKey) return;
    const el = contentRef.current!.querySelector<HTMLElement>(`[data-config-key="${CSS.escape(jumpKey)}"]`);
    setJumpKey(null);
    if (!el) return;
    el.scrollIntoView({ block: "center" });
    el.animate?.([{ backgroundColor: colors.hoverBg }, { backgroundColor: "transparent" }], { duration: 1600, easing: "ease-out" });
  }, [jumpKey, activeSection, colors.hoverBg]);

  const headerBtnStyle = buildHeaderBtnStyle(colors);
  const hoverIn = (e: React.MouseEvent<HTMLButtonElement>) => {
    e.currentTarget.style.backgroundColor = colors.hoverBg;
    e.currentTarget.style.color = colors.textLight;
  };
  const hoverOut = (e: React.MouseEvent<HTMLButtonElement>) => {
    e.currentTarget.style.backgroundColor = "transparent";
    e.currentTarget.style.color = colors.textDim;
  };

  const loadAll = useCallback(() => {
    const daemonP = window.loopAPI?.getDaemonInfo?.() ?? Promise.resolve(null);

    Promise.all([daemonP, fetchConfigSchema().catch(() => null), fetchGlobalConfig().catch(() => null), getImageStatus().catch(() => null)])
      .then(([d, sch, cfg, img]) => {
        if (d) setDaemonInfo(d);
        if (sch) setSchema(sch);
        if (cfg) setGlobalConfig(cfg);
        if (img) setImageStatus(img);
        setLoaded(true);
      })
      .catch(() => setLoaded(true));
  }, []);

  useEffect(() => {
    if (!open) return;
    setLoaded(false);
    loadAll();
  }, [open, loadAll]);

  // Refresh image status when a build completes.
  useEffect(() => {
    if (imageBuildStatus?.state === "completed") {
      getImageStatus().then(setImageStatus).catch(logErr("fetching image status"));
    }
  }, [imageBuildStatus]);

  // Load project config when channelId changes.
  useEffect(() => {
    setProjectConfigError(null);
    if (!open || !channelId) {
      setProjectConfig(null);
      return;
    }
    fetchProjectConfig(channelId)
      .then((c) => setProjectConfig(c))
      .catch((e: unknown) => {
        setProjectConfig(null);
        setProjectConfigError(e instanceof Error ? e.message : String(e));
      });
  }, [open, channelId]);

  const handleRestart = async () => {
    setRestarting(true);
    try {
      const info = await window.loopAPI?.restartDaemon?.();
      if (info) setDaemonInfo(info);
      onDaemonRestarted?.();
    } catch {
      /* ignore */
    }
    setRestarting(false);
  };

  // applyDesktop applies a global config's desktop settings (theme, font
  // sizes, islands, hidden sidebar pills, the composer's send mode) live.
  const applyDesktop = (desktop: any) => {
    if (!desktop) return;
    setThemeName(desktop.theme || "dark");
    setFontSizes(desktop.font_sizes ? { ...DEFAULT_FONT_SIZES, ...desktop.font_sizes } : { ...DEFAULT_FONT_SIZES });
    setIslands(desktop.islands ?? false);
    setHiddenPills(desktop.hidden_pills ?? []);
    setSendMode(desktop.send_mode);
  };

  // Re-fetches the global config into the forms, queued behind the saves.
  const refetchGlobalConfig = () => {
    void queued(globalQueueRef, () => fetchGlobalConfig().then(setGlobalConfig).catch(logErr("re-fetching global config")));
  };

  const handleSaveGlobalConfig = (content: string): Promise<string | null> =>
    queued(globalQueueRef, async () => {
      try {
        globalHashRef.current = await saveGlobalConfig(content, globalHashRef.current);
        try {
          applyDesktop(JSON.parse(content).desktop);
        } catch {
          /* ignore parse errors */
        }
        // Re-fetch so other sections see the updated values.
        refetchGlobalConfig();
        return null;
      } catch (e: any) {
        // Fetch the newer file, for Cancel to load.
        if (e instanceof ConfigChangedError) refetchGlobalConfig();
        return e.message ?? "Failed to save";
      }
    });

  const handleRestoreBuiltins = async (kind: BuiltinKind) => {
    setRestoringByKind((prev) => ({ ...prev, [kind]: true }));
    setRestoreMsgByKind((prev) => ({ ...prev, [kind]: null }));
    let msg: string;
    try {
      const result = await restoreBuiltins(kind);
      // Re-fetch global config so the form picks up newly-seeded entries.
      // Skip the overwrite if the user has unsaved global edits in the form —
      // setGlobalConfig would silently blow them away. The newly-seeded items
      // will be picked up on the next reopen / save cycle instead.
      const fresh = await fetchGlobalConfig().catch(() => null);
      if (fresh && !globalDirtyRef.current) setGlobalConfig(fresh);
      const added = result.added.length ? `Added: ${result.added.join(", ")}` : null;
      const patched = result.patched.length ? `Patched: ${result.patched.join(", ")}` : null;
      const skipped = result.skipped.length ? `Already present: ${result.skipped.join(", ")}` : null;
      msg = [added, patched, skipped].filter(Boolean).join(" · ") || "Nothing to restore";
    } catch (e: any) {
      msg = e?.message ?? "Restore failed";
    } finally {
      setRestoringByKind((prev) => ({ ...prev, [kind]: false }));
    }
    setRestoreMsgByKind((prev) => ({ ...prev, [kind]: msg }));
  };

  const handleReclaimSpace = async (unusedImages: boolean) => {
    setReclaiming(true);
    setReclaimMsg(null);
    let msg: string;
    try {
      msg = reclaimSummary(await reclaimDockerSpace(unusedImages));
    } catch (e: any) {
      msg = e?.message ?? "Reclaim failed";
    } finally {
      setReclaiming(false);
    }
    setReclaimMsg(msg);
  };

  const refetchProjectConfig = (id: string) => {
    void queued(projectQueueRef, () => fetchProjectConfig(id).then(setProjectConfig).catch(logErr("re-fetching project config")));
  };

  const handleSaveProjectConfig = (content: string): Promise<string | null> => {
    // The project forms only show while a channel's config is loaded.
    const id = channelId!;
    return queued(projectQueueRef, async () => {
      try {
        projectHashRef.current = await saveProjectConfig(id, content, projectHashRef.current);
        // Re-fetch so other sections see the updated values.
        refetchProjectConfig(id);
        return null;
      } catch (e: any) {
        if (e instanceof ConfigChangedError) refetchProjectConfig(id);
        return e.message ?? "Failed to save";
      }
    });
  };

  // A restore rewrote the file: re-fetch it so the forms show it, and apply
  // its desktop settings as a save would.
  const handleGlobalRestored = () => {
    fetchGlobalConfig()
      .then((cfg) => {
        setGlobalConfig(cfg);
        applyDesktop(cfg.content?.desktop);
      })
      .catch(logErr("re-fetching global config"));
  };

  // The project history only shows with a channel.
  const handleProjectRestored = () => {
    fetchProjectConfig(channelId!).then(setProjectConfig).catch(logErr("re-fetching project config"));
  };

  const handleFloatingSave = async () => {
    setSaving(true);
    if (globalDirty) await globalFormRef.current?.save();
    if (projectDirty) await projectFormRef.current?.save();
    setSaving(false);
  };

  const handleFloatingCancel = () => {
    globalFormRef.current?.cancel();
    projectFormRef.current?.cancel();
  };

  const tryClose = useCallback(() => {
    if (configDirty) {
      setShowDirtyModal(true);
    } else {
      onClose();
    }
  }, [configDirty, onClose]);

  // Close on Escape.
  const tryCloseRef = useRef(tryClose);
  tryCloseRef.current = tryClose;
  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") tryCloseRef.current();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open]);

  if (!open) return null;

  return (
    <div
      data-testid="settings-panel"
      style={{
        flex: 1,
        backgroundColor: colors.sidebar,
        display: "flex",
        flexDirection: "column",
        overflow: "hidden",
        borderRadius: colors.islandRadius,
        boxShadow: colors.islandShadow,
        border: colors.islandBorder,
      }}
    >
      {/* Drag region */}
      <div
        style={{
          height: 38,
          flexShrink: 0,
          display: "flex",
          alignItems: "center",
          paddingLeft: sidebarOpen === false ? 76 : 4,
          // Keeps the row clear of the Loop logo pinned over the top-right corner.
          paddingRight: 76,
          WebkitAppRegion: "drag",
        }}
      >
        {onOpenPalette && (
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
        {channel && <ChannelHeaderInfo channel={channel} colors={colors} />}
        <div style={{ flex: 1 }} />
      </div>

      {/* Header */}
      <div
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "space-between",
          padding: "3px 12px",
          borderBottom: `1px solid ${colors.border}`,
          flexShrink: 0,
          boxSizing: "border-box",
          height: 35,
        }}
      >
        <span
          style={{
            fontSize: 10,
            fontWeight: 700,
            color: colors.textDim,
            textTransform: "uppercase",
            letterSpacing: 1,
          }}
        >
          Settings
        </span>
        <button onClick={tryClose} title="Close panel" style={headerBtnStyle} onMouseEnter={hoverIn} onMouseLeave={hoverOut}>
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <line x1="18" y1="6" x2="6" y2="18" />
            <line x1="6" y1="6" x2="18" y2="18" />
          </svg>
        </button>
      </div>

      {/* Body: two-column layout */}
      <div style={{ flex: 1, display: "flex", overflow: "hidden" }}>
        {/* Left: section nav */}
        {loaded && (
          <div
            style={{
              width: 150,
              flexShrink: 0,
              borderRight: `1px solid ${colors.border}`,
              overflow: "auto",
              padding: "8px 0",
            }}
          >
            <SettingsSearchInput colors={colors} value={navQuery} onChange={setNavQuery} />

            {/* Global group */}
            {visibleGlobalNav.length > 0 && <NavGroupLabel colors={colors}>Global</NavGroupLabel>}
            {visibleGlobalNav.map((n) => (
              <NavEntry key={n.id} id={n.id} name={n.name} activeSection={activeSection} hits={globalHits?.get(n.name)} colors={colors} onOpen={openSearchHit} />
            ))}

            {/* Project group */}
            {visibleProjectNav.length > 0 && (
              <>
                <div style={{ height: 1, backgroundColor: colors.border, margin: "8px 12px" }} />
                <NavGroupLabel colors={colors}>Project</NavGroupLabel>
                {visibleProjectNav.map((n) => (
                  <NavEntry key={n.id} id={n.id} name={n.name} activeSection={activeSection} hits={projectHits?.get(n.name)} colors={colors} onOpen={openSearchHit} />
                ))}
              </>
            )}

            {visibleGlobalNav.length === 0 && visibleProjectNav.length === 0 && (
              <div data-testid="settings-search-empty" style={{ fontSize: 11, color: colors.textDim, padding: "6px 16px" }}>
                No matching settings
              </div>
            )}
          </div>
        )}

        {/* Right: section content */}
        <div
          ref={contentRef}
          style={{
            flex: 1,
            display: "flex",
            flexDirection: "column",
            overflow: activeSection.includes("json") || activeSection.includes("history") ? "hidden" : "auto",
            padding: "16px 16px 24px",
          }}
        >
          {!loaded ? (
            <div style={{ color: colors.textDim, fontSize: 13, padding: "20px 0", textAlign: "center" }}>Loading...</div>
          ) : (
            <>
              {activeSection === "Daemon" && <DaemonSection colors={colors} daemonInfo={daemonInfo} restarting={restarting} onRestart={handleRestart} />}

              {activeSection === "Docker Image" && (
                <DockerImageSection colors={colors} imageBuildStatus={imageBuildStatus} imageStatus={imageStatus} imageUpdateAvailable={imageUpdateAvailable} onRebuildImage={onRebuildImage} />
              )}

              {activeSection === "Containers" && <ContainersSection colors={colors} reclaiming={reclaiming} reclaimMsg={reclaimMsg} onReclaim={handleReclaimSpace} />}

              {activeSection === "__global_json__" && globalConfig && (
                <ConfigForm
                  ref={globalFormRef}
                  title="Global Config"
                  schema={schema}
                  config={globalConfig}
                  onSave={handleSaveGlobalConfig}
                  isGlobal={true}
                  colors={colors}
                  onDirtyChange={setGlobalDirty}
                  jsonOnly
                />
              )}

              {activeSection === "__global_history__" && globalConfig && <ConfigHistory colors={colors} refreshKey={globalConfig} dirty={globalDirty} onRestored={handleGlobalRestored} />}

              {globalConfig && globalSchemaSections.includes(activeSection) && (
                <>
                  {(activeSection === "Workflows" || activeSection === "Prompt Shortcuts") &&
                    (() => {
                      const k: BuiltinKind = activeSection === "Workflows" ? "workflows" : "shortcuts";
                      return <RestoreBuiltinsBar colors={colors} kind={k} restoring={restoringByKind[k]} message={restoreMsgByKind[k]} onClick={handleRestoreBuiltins} />;
                    })()}
                  {activeSection === "Backup" && <BackupBar colors={colors} refreshKey={globalConfig} dirty={globalDirty} onKeyCreated={handleGlobalRestored} />}
                  <ConfigForm
                    ref={globalFormRef}
                    title="Global Config"
                    schema={schema}
                    config={globalConfig}
                    onSave={handleSaveGlobalConfig}
                    isGlobal={true}
                    colors={colors}
                    onDirtyChange={setGlobalDirty}
                    visibleSection={activeSection}
                  />
                  {activeSection === "Plugins" && <GlobalPluginsSection colors={colors} onConfigChanged={() => fetchGlobalConfig().then(setGlobalConfig).catch(logErr("re-fetching global config"))} />}
                </>
              )}

              {(activeSection === "__project_json__" || activeSection === "__project_plugins__" || activeSection.startsWith("__proj_")) && projectConfig && channelId && (
                <ProjectTrustNotice
                  channelId={channelId}
                  colors={colors}
                  refreshKey={projectConfig}
                  onTrusted={() => {
                    onProjectTrusted?.();
                    window.dispatchEvent(new Event(PLUGINS_CHANGED));
                  }}
                />
              )}

              {activeSection === "__project_plugins__" && channelId && (
                <ProjectPluginsSection colors={colors} channelId={channelId} onConfigChanged={() => fetchProjectConfig(channelId).then(setProjectConfig).catch(logErr("re-fetching project config"))} />
              )}

              {activeSection === "__project_history__" && channelId && (
                <ConfigHistory channelId={channelId} colors={colors} refreshKey={projectConfig} dirty={projectDirty} onRestored={handleProjectRestored} />
              )}

              {(activeSection === "__project_json__" || activeSection.startsWith("__proj_")) && projectConfigError && (
                <div data-testid="project-config-error" style={{ fontSize: 12, color: colors.error, padding: "12px 0" }}>
                  {projectConfigError}
                </div>
              )}

              {activeSection === "__project_json__" && projectConfig && (
                <ConfigForm
                  ref={projectFormRef}
                  title="Project Config"
                  schema={schema}
                  config={projectConfig}
                  onSave={handleSaveProjectConfig}
                  isGlobal={false}
                  colors={colors}
                  onDirtyChange={setProjectDirty}
                  jsonOnly
                />
              )}

              {activeSection.startsWith("__proj_") && projectConfig && (
                <ConfigForm
                  ref={projectFormRef}
                  title="Project Config"
                  schema={schema}
                  config={projectConfig}
                  onSave={handleSaveProjectConfig}
                  isGlobal={false}
                  colors={colors}
                  onDirtyChange={setProjectDirty}
                  visibleSection={activeSection.replace("__proj_", "")}
                  inheritedConfig={globalConfig?.content ?? null}
                />
              )}
            </>
          )}
        </div>
      </div>

      {/* Floating save/cancel bar */}
      {configDirty && (
        <div
          style={{
            padding: "10px 16px",
            borderTop: `1px solid ${colors.border}`,
            display: "flex",
            gap: 8,
            justifyContent: "flex-end",
            alignItems: "center",
            backgroundColor: colors.sidebar,
            flexShrink: 0,
          }}
        >
          <button
            onClick={handleFloatingCancel}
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
            onClick={handleFloatingSave}
            disabled={saving}
            style={{
              padding: "6px 14px",
              backgroundColor: colors.active,
              border: "none",
              borderRadius: 6,
              color: colors.white,
              fontSize: 12,
              fontWeight: 500,
              cursor: saving ? "default" : "pointer",
              opacity: saving ? 0.6 : 1,
              fontFamily: "inherit",
            }}
          >
            {saving ? "Saving..." : "Save"}
          </button>
        </div>
      )}

      {/* Inline keyframes for spinner */}
      <style>{`@keyframes spin { to { transform: rotate(360deg); } }`}</style>

      {/* Unsaved changes confirmation modal */}
      {showDirtyModal && (
        <div
          style={{ position: "fixed", inset: 0, zIndex: 9999, display: "flex", alignItems: "center", justifyContent: "center", backgroundColor: "rgba(0,0,0,0.5)" }}
          onClick={() => setShowDirtyModal(false)}
        >
          <div style={{ backgroundColor: colors.surface, borderRadius: 12, padding: "20px 24px", maxWidth: 360, boxShadow: "0 8px 32px rgba(0,0,0,0.3)" }} onClick={(e) => e.stopPropagation()}>
            <div style={{ fontSize: 14, fontWeight: 600, color: colors.text, marginBottom: 8 }}>Unsaved Changes</div>
            <div style={{ fontSize: 13, color: colors.textDim, marginBottom: 16, lineHeight: 1.5 }}>You have unsaved config changes. Discard them and close?</div>
            <div style={{ display: "flex", gap: 8, justifyContent: "flex-end" }}>
              <button
                onClick={() => setShowDirtyModal(false)}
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
                  setShowDirtyModal(false);
                  handleFloatingCancel();
                  onClose();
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
                Discard & Close
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

function RestoreBuiltinsBar({
  colors,
  kind,
  restoring,
  message,
  onClick,
}: {
  colors: ColorPalette;
  kind: BuiltinKind;
  restoring: boolean;
  message: string | null;
  onClick: (kind: BuiltinKind) => void;
}) {
  const label = kind === "workflows" ? "Restore built-in workflows" : "Restore built-in shortcuts";
  return (
    <div
      data-testid={`restore-builtins-${kind}`}
      style={{
        display: "flex",
        gap: 10,
        alignItems: "center",
        marginBottom: 12,
        padding: "8px 10px",
        backgroundColor: colors.bg,
        border: `1px solid ${colors.border}`,
        borderRadius: 6,
      }}
    >
      <button
        onClick={() => onClick(kind)}
        disabled={restoring}
        style={{
          padding: "5px 10px",
          backgroundColor: "transparent",
          border: `1px solid ${colors.border}`,
          borderRadius: 5,
          color: colors.text,
          fontSize: 11,
          cursor: restoring ? "default" : "pointer",
          opacity: restoring ? 0.6 : 1,
          fontFamily: "inherit",
        }}
      >
        {restoring ? "Restoring…" : label}
      </button>
      <span style={{ fontSize: 11, color: colors.textDim, lineHeight: 1.4 }}>{message ?? "Re-adds any built-ins missing from your config. Items you kept (or modified) are left untouched."}</span>
    </div>
  );
}

function NavGroupLabel({ colors, children }: { colors: ColorPalette; children: React.ReactNode }) {
  return (
    <div
      style={{
        fontSize: 9,
        fontWeight: 700,
        color: colors.textDim,
        textTransform: "uppercase",
        letterSpacing: 1,
        padding: "6px 16px 2px",
      }}
    >
      {children}
    </div>
  );
}

function SettingsSearchInput({ colors, value, onChange }: { colors: ColorPalette; value: string; onChange: (v: string) => void }) {
  return (
    <div style={{ padding: "0 8px 6px" }}>
      <input
        data-testid="settings-search"
        type="search"
        value={value}
        placeholder="Search settings"
        spellCheck={false}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape" && value) {
            e.stopPropagation();
            onChange("");
          }
        }}
        style={{
          width: "100%",
          boxSizing: "border-box",
          padding: "4px 8px",
          fontSize: 11,
          fontFamily: "inherit",
          color: colors.text,
          backgroundColor: colors.bg,
          border: `1px solid ${colors.border}`,
          borderRadius: 5,
          outline: "none",
        }}
      />
    </div>
  );
}

// NavEntry is a sidebar section, and while searching, the keys inside it
// that matched; clicking a key opens the section on that field.
function NavEntry({
  id,
  name,
  activeSection,
  hits,
  colors,
  onOpen,
}: {
  id: string;
  name: string;
  activeSection: string;
  hits?: SettingsKeyMatch[];
  colors: ColorPalette;
  onOpen: (section: string, field: string | null) => void;
}) {
  return (
    <>
      <NavButton name={name} active={activeSection === id} colors={colors} onClick={() => onOpen(id, null)} />
      {hits?.map((h) => (
        <button
          key={h.path}
          data-testid={`settings-search-hit-${h.path}`}
          title={h.path}
          onClick={() => onOpen(id, h.field)}
          style={{
            display: "block",
            width: "100%",
            textAlign: "left",
            padding: "2px 16px 2px 26px",
            border: "none",
            background: "transparent",
            color: colors.textDim,
            fontSize: 10,
            fontFamily: fonts.mono,
            cursor: "pointer",
            overflow: "hidden",
            textOverflow: "ellipsis",
            whiteSpace: "nowrap",
          }}
          onMouseEnter={(e) => {
            e.currentTarget.style.color = colors.text;
          }}
          onMouseLeave={(e) => {
            e.currentTarget.style.color = colors.textDim;
          }}
        >
          {h.path}
        </button>
      ))}
    </>
  );
}

function NavButton({ name, active, colors, onClick }: { name: string; active: boolean; colors: ColorPalette; onClick: () => void }) {
  const testId = `settings-nav-${name.toLowerCase().replace(/\s+/g, "-")}`;
  return (
    <button
      data-testid={testId}
      onClick={onClick}
      style={{
        display: "block",
        width: "100%",
        textAlign: "left",
        padding: "6px 16px",
        border: "none",
        background: active ? colors.hoverBg : "transparent",
        color: active ? colors.text : colors.textDim,
        fontSize: 12,
        fontWeight: active ? 600 : 400,
        cursor: "pointer",
        fontFamily: "inherit",
        borderLeft: active ? `2px solid ${colors.active}` : "2px solid transparent",
      }}
    >
      {name}
    </button>
  );
}

function DaemonSection({ colors, daemonInfo, restarting, onRestart }: { colors: ColorPalette; daemonInfo: DaemonInfo | null; restarting: boolean; onRestart: () => void }) {
  return (
    <>
      {daemonInfo && (
        <div
          style={{
            backgroundColor: colors.bg,
            borderRadius: 8,
            padding: "10px 12px",
            marginBottom: 12,
            fontSize: 12,
            fontFamily: fonts.mono,
          }}
        >
          <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: daemonInfo.binaryPath ? 6 : 0 }}>
            <span style={{ color: colors.textDim }}>Status</span>
            <span style={{ display: "flex", alignItems: "center", gap: 6 }}>
              <span
                style={{
                  width: 6,
                  height: 6,
                  borderRadius: "50%",
                  backgroundColor: daemonInfo.running ? colors.active : colors.error,
                  display: "inline-block",
                }}
              />
              <span
                style={{
                  color: daemonInfo.running ? colors.active : colors.error,
                  fontWeight: 500,
                }}
              >
                {daemonInfo.running ? "Running" : "Stopped"}
              </span>
            </span>
          </div>
          {daemonInfo.binaryPath && (
            <div style={{ display: "flex", justifyContent: "space-between", alignItems: "baseline", gap: 12 }}>
              <span style={{ color: colors.textDim, flexShrink: 0 }}>Binary</span>
              <span style={{ color: colors.text, wordBreak: "break-all", textAlign: "right" }}>{daemonInfo.binaryPath}</span>
            </div>
          )}
        </div>
      )}

      <div style={{ display: "flex", gap: 8, marginBottom: 12 }}>
        <button
          onClick={onRestart}
          disabled={restarting}
          style={{
            flex: 1,
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            gap: 6,
            padding: "8px 12px",
            backgroundColor: colors.bg,
            border: `1px solid ${colors.border}`,
            borderRadius: 8,
            color: restarting ? colors.textDim : colors.text,
            fontSize: 12,
            cursor: restarting ? "default" : "pointer",
            fontFamily: "inherit",
          }}
          onMouseEnter={(e) => {
            e.currentTarget.style.borderColor = colors.textDim;
          }}
          onMouseLeave={(e) => {
            e.currentTarget.style.borderColor = colors.border;
          }}
        >
          <svg
            width="12"
            height="12"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
            style={restarting ? { animation: "spin 1s linear infinite" } : undefined}
          >
            <path d="M21 12a9 9 0 1 1-3-6.7" />
            <polyline points="21,3 21,9 15,9" />
          </svg>
          {restarting ? "Restarting..." : "Restart Daemon"}
        </button>
      </div>
    </>
  );
}

function DockerImageSection({
  colors,
  imageBuildStatus,
  imageStatus,
  imageUpdateAvailable,
  onRebuildImage,
}: {
  colors: ColorPalette;
  imageBuildStatus?: ImageBuildStatusData | null;
  imageStatus: ImageStatusResponse | null;
  imageUpdateAvailable?: ImageUpdateAvailableData | null;
  onRebuildImage?: () => void;
}) {
  return (
    <>
      <div
        style={{
          backgroundColor: colors.bg,
          borderRadius: 8,
          padding: "10px 12px",
          marginBottom: 12,
          fontSize: 12,
          fontFamily: fonts.mono,
        }}
      >
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 6 }}>
          <span style={{ color: colors.textDim }}>Status</span>
          <span style={{ display: "flex", alignItems: "center", gap: 6 }}>
            <span
              style={{
                width: 6,
                height: 6,
                borderRadius: "50%",
                backgroundColor: imageBuildStatus?.state === "building" ? colors.warning : imageBuildStatus?.state === "failed" ? colors.error : colors.active,
                display: "inline-block",
              }}
            />
            <span
              style={{
                color: imageBuildStatus?.state === "building" ? colors.warning : imageBuildStatus?.state === "failed" ? colors.error : colors.active,
                fontWeight: 500,
              }}
            >
              {imageBuildStatus?.state === "building" ? "Building" : imageBuildStatus?.state === "failed" ? "Failed" : "Ready"}
              {imageBuildStatus?.phase ? ` — ${imageBuildStatus.phase}` : ""}
            </span>
          </span>
        </div>
        {imageStatus?.versions && (
          <>
            <div style={{ display: "flex", justifyContent: "space-between", alignItems: "baseline", gap: 12, marginBottom: 4 }}>
              <span style={{ color: colors.textDim, flexShrink: 0 }}>Loop</span>
              <span style={{ color: colors.text }}>{imageStatus.versions.loop_version || "unknown"}</span>
            </div>
            <div style={{ display: "flex", justifyContent: "space-between", alignItems: "baseline", gap: 12, marginBottom: 4 }}>
              <span style={{ color: colors.textDim, flexShrink: 0 }}>Claude</span>
              <span style={{ color: colors.text }}>{imageStatus.versions.claude_version || "unknown"}</span>
            </div>
            <div style={{ display: "flex", justifyContent: "space-between", alignItems: "baseline", gap: 12 }}>
              <span style={{ color: colors.textDim, flexShrink: 0 }}>Built</span>
              <span style={{ color: colors.text }}>{imageStatus.versions.built_at || "unknown"}</span>
            </div>
          </>
        )}
      </div>

      {imageUpdateAvailable && (
        <div
          style={{
            backgroundColor: "rgba(255, 200, 50, 0.1)",
            border: `1px solid rgba(255, 200, 50, 0.3)`,
            borderRadius: 8,
            padding: "8px 12px",
            marginBottom: 12,
            fontSize: 12,
            color: colors.warning,
          }}
        >
          Claude Code update available: v{imageUpdateAvailable.current_version} → v{imageUpdateAvailable.latest_version}
        </div>
      )}

      {imageBuildStatus?.state === "failed" && imageBuildStatus.error && (
        <div
          style={{
            fontSize: 11,
            color: colors.error,
            marginBottom: 8,
          }}
        >
          {imageBuildStatus.error}
        </div>
      )}

      <div style={{ display: "flex", gap: 8, marginBottom: 12 }}>
        <button
          onClick={onRebuildImage}
          disabled={imageBuildStatus?.state === "building"}
          style={{
            flex: 1,
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            gap: 6,
            padding: "8px 12px",
            backgroundColor: colors.bg,
            border: `1px solid ${colors.border}`,
            borderRadius: 8,
            color: imageBuildStatus?.state === "building" ? colors.textDim : colors.text,
            fontSize: 12,
            cursor: imageBuildStatus?.state === "building" ? "default" : "pointer",
            fontFamily: "inherit",
          }}
          onMouseEnter={(e) => {
            e.currentTarget.style.borderColor = colors.textDim;
          }}
          onMouseLeave={(e) => {
            e.currentTarget.style.borderColor = colors.border;
          }}
        >
          <svg
            width="12"
            height="12"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
            style={imageBuildStatus?.state === "building" ? { animation: "spin 1s linear infinite" } : undefined}
          >
            <path d="M21 12a9 9 0 1 1-3-6.7" />
            <polyline points="21,3 21,9 15,9" />
          </svg>
          {imageBuildStatus?.state === "building" ? "Building..." : "Rebuild Image"}
        </button>
      </div>
    </>
  );
}

function ContainersSection({ colors, reclaiming, reclaimMsg, onReclaim }: { colors: ColorPalette; reclaiming: boolean; reclaimMsg: string | null; onReclaim: (unusedImages: boolean) => void }) {
  const [confirming, setConfirming] = useState(false);
  const [unusedImages, setUnusedImages] = useState(false);
  const [estimate, setEstimate] = useState<DockerReclaimable | null>(null);
  const [estimateErr, setEstimateErr] = useState<string | null>(null);

  // Estimate on open, and again once a reclaim is done: quickly without the
  // volume sizes, then with them, which can take minutes.
  useEffect(() => {
    if (reclaiming) return;
    let cancelled = false;
    let sized = false;
    const fail = (e: any) => {
      if (!cancelled) setEstimateErr(e?.message ?? "Couldn't read Docker's disk usage");
    };
    getReclaimable()
      .then((e) => {
        if (cancelled || sized) return;
        setEstimate(e);
        setEstimateErr(null);
      })
      .catch(fail);
    getReclaimable(true)
      .then((e) => {
        if (cancelled) return;
        sized = true;
        setEstimate(e);
        setEstimateErr(null);
      })
      .catch(fail);
    return () => {
      cancelled = true;
    };
  }, [reclaiming]);

  const rows = estimate ? reclaimRows(estimate) : [];
  const total = rows.reduce((sum, r) => sum + (r.optIn && !unusedImages ? 0 : (r.bytes ?? 0)), 0);

  return (
    <>
      <div
        style={{
          backgroundColor: colors.bg,
          borderRadius: 8,
          padding: "10px 12px",
          marginBottom: 12,
          fontSize: 12,
          color: colors.textDim,
          lineHeight: 1.5,
        }}
      >
        Reclaim Docker disk by pruning the BuildKit cache (<code style={{ fontFamily: fonts.mono }}>docker builder prune -a</code>, reusable cache too, which is where the space usually is), dangling
        images, anonymous volumes no container uses and the Chrome profiles of deleted channels. Named volumes are kept, and so are Loop's images —{" "}
        <code style={{ fontFamily: fonts.mono }}>loop-agent</code>, Chrome, embeddings and your project images. Build-cache pruning is daemon-wide, not scoped to Loop, and the next image build will be
        slower.
      </div>

      <div data-testid="reclaim-estimate" style={{ fontSize: 12, color: colors.text, marginBottom: 12, lineHeight: 1.7 }}>
        {estimateErr && <div style={{ color: colors.error }}>{estimateErr}</div>}
        {!estimate && !estimateErr && <div style={{ color: colors.textDim }}>Reading Docker's disk usage…</div>}
        {rows.map((r) => (
          <div key={r.label} style={{ display: "flex", alignItems: "center", gap: 8, color: r.optIn && !unusedImages ? colors.textDim : colors.text }}>
            {r.optIn ? (
              <label style={{ flex: 1, display: "flex", alignItems: "center", gap: 6, cursor: "pointer" }} title={estimate?.unused_image_tags.join("\n")}>
                <input data-testid="reclaim-unused-images" type="checkbox" checked={unusedImages} onChange={(e) => setUnusedImages(e.target.checked)} />
                {r.label}
              </label>
            ) : (
              <span style={{ flex: 1 }}>{r.label}</span>
            )}
            <span style={{ fontFamily: fonts.mono, color: r.bytes === null ? colors.textDim : undefined }}>{r.bytes === null ? "sizing…" : formatBytes(r.bytes)}</span>
          </div>
        ))}
        {estimate && (
          <div style={{ display: "flex", gap: 8, borderTop: `1px solid ${colors.border}`, marginTop: 4, paddingTop: 4, fontWeight: 600 }}>
            <span style={{ flex: 1 }}>Total, about</span>
            <span style={{ fontFamily: fonts.mono }}>
              {formatBytes(total)}
              {estimate.volumes_sized ? "" : " + volumes"}
            </span>
          </div>
        )}
        {unusedImages && <div style={{ color: colors.textDim, fontSize: 11 }}>Unused images are pulled or built again when something needs them.</div>}
      </div>

      {confirming ? (
        <div style={{ display: "flex", gap: 8, marginBottom: 12 }}>
          <button
            data-testid="reclaim-confirm"
            onClick={() => {
              setConfirming(false);
              onReclaim(unusedImages);
            }}
            style={{
              flex: 1,
              padding: "8px 12px",
              backgroundColor: colors.error,
              border: `1px solid ${colors.error}`,
              borderRadius: 8,
              color: "#fff",
              fontSize: 12,
              cursor: "pointer",
              fontFamily: "inherit",
            }}
          >
            Prune now
          </button>
          <button
            onClick={() => setConfirming(false)}
            style={{
              flex: 1,
              padding: "8px 12px",
              backgroundColor: colors.bg,
              border: `1px solid ${colors.border}`,
              borderRadius: 8,
              color: colors.text,
              fontSize: 12,
              cursor: "pointer",
              fontFamily: "inherit",
            }}
          >
            Cancel
          </button>
        </div>
      ) : (
        <div style={{ display: "flex", gap: 8, marginBottom: 12 }}>
          <button
            data-testid="reclaim-space"
            onClick={() => setConfirming(true)}
            disabled={reclaiming}
            style={{
              flex: 1,
              display: "flex",
              alignItems: "center",
              justifyContent: "center",
              gap: 6,
              padding: "8px 12px",
              backgroundColor: colors.bg,
              border: `1px solid ${colors.border}`,
              borderRadius: 8,
              color: reclaiming ? colors.textDim : colors.text,
              fontSize: 12,
              cursor: reclaiming ? "default" : "pointer",
              fontFamily: "inherit",
            }}
            onMouseEnter={(e) => {
              e.currentTarget.style.borderColor = colors.textDim;
            }}
            onMouseLeave={(e) => {
              e.currentTarget.style.borderColor = colors.border;
            }}
          >
            {reclaiming ? "Reclaiming…" : "Reclaim Docker space"}
          </button>
        </div>
      )}

      {reclaimMsg && <div style={{ fontSize: 11, color: colors.textDim, lineHeight: 1.5 }}>{reclaimMsg}</div>}
    </>
  );
}
