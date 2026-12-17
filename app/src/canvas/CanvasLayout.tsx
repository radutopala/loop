import { useCallback, useEffect, useRef, useState } from "react";
import type { SideView } from "../components/layout/LearnSplit";
import type { AgentInfo } from "../hooks/useAgentRegistry";
import type { ContainerStatsByType } from "../hooks/useContainerStats";
import { usePluginPanels } from "../plugins/PluginPanelsContext";
import { EmptyLayoutPicker } from "../splitPane/AddPanelButton";
import { useTheme } from "../ThemeContext";
import { EXCLUSIVE_PANELS, type LeafNode, type PanelType, type PaneMeta, SINGLETON_PANELS, takesOpenMode } from "../types/panels";
import { CanvasLearnDock, LEARN_DOCK_GAP } from "./CanvasLearnDock";
import { CanvasTile } from "./CanvasTile";
import { canvasAddRows } from "./canvasAddRows";
import { DEFAULT_TILE_SIZES, findNonOverlappingPosition } from "./tilePlacement";
import type { CanvasNode, CanvasTile as CanvasTileType } from "./types";

const DOT_SPACING = 20;
const MIN_ZOOM = 0.25;
const MAX_ZOOM = 2;

interface CanvasLayoutProps {
  canvas: CanvasNode;
  renderLeaf: (leaf: LeafNode) => React.ReactNode;
  agentInfoMap?: Map<string, AgentInfo>;
  containerStats?: ContainerStatsByType;
  onCanvasChange: (canvas: CanvasNode) => void;
  hiddenPanels?: PanelType[];
  /** The Learn view, docked to its tile while it's up (see
   * CanvasLearnDock). */
  learnDock?: LearnDock;
  /** Set to what UI steps do on the canvas. */
  controlRef?: React.MutableRefObject<CanvasControl | null>;
}

/** What UI steps do on a canvas besides changing its tiles. */
export interface CanvasControl {
  /** The tile filling the view, if one does. */
  maximized(): string | null;
  /** c with the tile id filling the view, the one that did put back; with
   *  null, just that. */
  maximize(c: CanvasNode, id: string | null): CanvasNode;
}

export interface LearnDock {
  /** The tile it docks to; the chat's by default (a side chat's view docks
   *  to its pane's). */
  tileId?: string;
  shown: boolean;
  view?: SideView;
  ms: number;
  running: boolean;
  pane: React.ReactNode;
  ref?: React.Ref<HTMLDivElement>;
}

/** Free-form canvas layout with draggable/resizable tiles, pan & zoom. */
export function CanvasLayout({ canvas, renderLeaf, agentInfoMap, containerStats, onCanvasChange, hiddenPanels, learnDock, controlRef }: CanvasLayoutProps) {
  const pluginPanels = usePluginPanels();
  const { colors } = useTheme();
  const [showAddMenu, setShowAddMenu] = useState<{ x: number; y: number } | null>(null);
  const [maximizedId, setMaximizedId] = useState<string | null>(null);
  const savedBoundsRef = useRef<{ x: number; y: number; width: number; height: number } | null>(null);
  const containerRef = useRef<HTMLDivElement>(null);
  const addMenuRef = useRef<HTMLDivElement>(null);
  const isPanning = useRef(false);

  const vp = canvas.viewport;

  const setViewport = useCallback(
    (x: number, y: number, zoom: number) => {
      onCanvasChange({ ...canvas, viewport: { x, y, zoom } });
    },
    [canvas, onCanvasChange],
  );

  // Auto-center tiles when viewport is at the default {0,0,1} (initial load or after reset).
  const canvasForCenter = canvas; // capture for effect
  useEffect(() => {
    if (canvasForCenter.tiles.length === 0) return;
    if (vp.x !== 0 || vp.y !== 0 || vp.zoom !== 1) return;
    const rect = boxOf(containerRef);
    const minX = Math.min(...canvasForCenter.tiles.map((t) => t.x));
    const minY = Math.min(...canvasForCenter.tiles.map((t) => t.y));
    const maxX = Math.max(...canvasForCenter.tiles.map((t) => t.x + t.width));
    const maxY = Math.max(...canvasForCenter.tiles.map((t) => t.y + t.height));
    const contentW = maxX - minX;
    const contentH = maxY - minY;
    const zoom = Math.min(1, (rect.width * 0.9) / contentW, (rect.height * 0.9) / contentH);
    const offsetX = (rect.width - contentW * zoom) / 2 - minX * zoom;
    const offsetY = (rect.height - contentH * zoom) / 2 - minY * zoom;
    onCanvasChange({ ...canvasForCenter, viewport: { x: offsetX, y: offsetY, zoom } });
  }, [vp.x, vp.y, vp.zoom]); // eslint-disable-line react-hooks/exhaustive-deps

  // A drag reports several moves between renders: each builds on the canvas
  // the previous one made, not on the last one rendered, or its move is lost.
  // The ref takes the canvas prop only when the prop changes: a render before
  // the parent has taken the last change still has the canvas from before it.
  const canvasRef = useRef(canvas);
  const propRef = useRef(canvas);
  if (propRef.current !== canvas) {
    propRef.current = canvas;
    canvasRef.current = canvas;
  }

  const commit = useCallback(
    (next: CanvasNode) => {
      canvasRef.current = next;
      onCanvasChange(next);
    },
    [onCanvasChange],
  );

  const handleMoveTile = useCallback(
    (id: string, dx: number, dy: number) => {
      const c = canvasRef.current;
      commit({
        ...c,
        tiles: c.tiles.map((t) => (t.id === id ? { ...t, x: t.x + dx, y: t.y + dy } : t)),
      });
    },
    [commit],
  );

  const handleResizeTile = useCallback(
    (id: string, width: number, height: number) => {
      const c = canvasRef.current;
      commit({
        ...c,
        tiles: c.tiles.map((t) => (t.id === id ? { ...t, width, height } : t)),
      });
    },
    [commit],
  );

  const handleBringToFront = useCallback(
    (id: string) => {
      const c = canvasRef.current;
      const maxZ = Math.max(...c.tiles.map((t) => t.zIndex), 0);
      const tile = c.tiles.find((t) => t.id === id);
      if (tile && tile.zIndex < maxZ) {
        commit({
          ...c,
          tiles: c.tiles.map((t) => (t.id === id ? { ...t, zIndex: maxZ + 1 } : t)),
        });
      }
    },
    [commit],
  );

  const handleCloseTile = useCallback(
    (id: string) => {
      onCanvasChange({
        ...canvas,
        tiles: canvas.tiles.filter((t) => t.id !== id),
      });
    },
    [canvas, onCanvasChange],
  );

  // The tile filling the view: maximizing one saves its place and size to
  // put it back to.
  const maximizedRef = useRef<string | null>(null);
  maximizedRef.current = maximizedId;

  const restored = useCallback((c: CanvasNode, id: string): CanvasNode => {
    const saved = savedBoundsRef.current;
    savedBoundsRef.current = null;
    maximizedRef.current = null;
    setMaximizedId(null);
    // Set by maximized, which marks a tile maximized.
    return { ...c, tiles: c.tiles.map((t) => (t.id === id ? { ...t, ...saved } : t)) };
  }, []);

  const maximized = useCallback((c: CanvasNode, id: string): CanvasNode => {
    const tile = c.tiles.find((t) => t.id === id);
    if (!tile) return c;
    // Fill the visible viewport.
    savedBoundsRef.current = { x: tile.x, y: tile.y, width: tile.width, height: tile.height };
    const v = c.viewport;
    const rect = containerRef.current?.getBoundingClientRect();
    const w = (rect?.width ?? 1200) / v.zoom;
    const h = (rect?.height ?? 800) / v.zoom;
    const worldX = -v.x / v.zoom;
    const worldY = -v.y / v.zoom;
    const maxZ = Math.max(...c.tiles.map((t) => t.zIndex), 0);
    maximizedRef.current = id;
    setMaximizedId(id);
    return { ...c, tiles: c.tiles.map((t) => (t.id === id ? { ...t, x: worldX + 10 / v.zoom, y: worldY + 10 / v.zoom, width: w - 20 / v.zoom, height: h - 20 / v.zoom, zIndex: maxZ + 1 } : t)) };
  }, []);

  const handleToggleMaximize = useCallback(
    (id: string) => {
      const c = canvasRef.current;
      onCanvasChange(maximizedRef.current === id ? restored(c, id) : maximized(c, id));
    },
    [onCanvasChange, restored, maximized],
  );

  if (controlRef) {
    controlRef.current = {
      maximized: () => maximizedRef.current,
      maximize: (c, id) => {
        const current = maximizedRef.current;
        if (current === id) return c;
        const next = current ? restored(c, current) : c;
        return id ? maximized(next, id) : next;
      },
    };
  }

  /** Convert screen coordinates to world coordinates. */
  const screenToWorld = useCallback(
    (screenX: number, screenY: number) => {
      const rect = boxOf(containerRef);
      return {
        x: (screenX - rect.left - vp.x) / vp.zoom,
        y: (screenY - rect.top - vp.y) / vp.zoom,
      };
    },
    [vp],
  );

  const handleAddTile = useCallback(
    (panel: PanelType, position?: { x: number; y: number }, meta?: PaneMeta) => {
      // Default position: center of the visible viewport.
      let worldPos: { x: number; y: number };
      if (position) {
        worldPos = position;
      } else if (showAddMenu) {
        const rect = boxOf(containerRef);
        worldPos = screenToWorld(rect.left + showAddMenu.x, rect.top + showAddMenu.y);
      } else {
        const rect = boxOf(containerRef);
        worldPos = screenToWorld(rect.left + rect.width / 2 - 250, rect.top + rect.height / 2 - 200);
      }
      const maxZ = Math.max(...canvas.tiles.map((t) => t.zIndex), 0);
      const id = `${panel}-${Date.now()}`;
      const { w: tileW, h: tileH } = DEFAULT_TILE_SIZES[panel] ?? { w: 500, h: 400 };
      // Nudge position to avoid overlapping existing tiles.
      const adjusted = findNonOverlappingPosition(worldPos.x, worldPos.y, tileW, tileH, canvas.tiles);
      const openMode = takesOpenMode(panel) ? meta?.openMode : undefined;
      const plugin = panel === "plugin" ? meta?.plugin : undefined;
      const newTile: CanvasTileType = {
        id,
        panel,
        x: adjusted.x,
        y: adjusted.y,
        width: tileW,
        height: tileH,
        zIndex: maxZ + 1,
        ...(openMode ? { openMode } : {}),
        ...(plugin ? { plugin } : {}),
      };
      const newTiles: CanvasTileType[] = [newTile];
      if (panel === "editor" && !canvas.tiles.some((t) => t.panel === "file-tree")) {
        const { w: ftW, h: ftH } = DEFAULT_TILE_SIZES["file-tree"] ?? { w: 500, h: 400 };
        const ftPreferred = findNonOverlappingPosition(adjusted.x - ftW - 20, adjusted.y, ftW, ftH, [...canvas.tiles, newTile]);
        newTiles.push({
          id: `file-tree-${Date.now()}`,
          panel: "file-tree",
          x: ftPreferred.x,
          y: ftPreferred.y,
          width: ftW,
          height: ftH,
          zIndex: maxZ + 2,
        });
      }
      onCanvasChange({
        ...canvas,
        tiles: [...canvas.tiles, ...newTiles],
      });
      setShowAddMenu(null);
    },
    [canvas, showAddMenu, onCanvasChange, screenToWorld],
  );

  const handleDoubleClick = useCallback((e: React.MouseEvent) => {
    if ((e.target as HTMLElement).closest("[data-canvas-tile]")) return;
    const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
    setShowAddMenu({ x: e.clientX - rect.left, y: e.clientY - rect.top });
  }, []);

  // --- Zoom: Ctrl+scroll or pinch (non-passive to allow preventDefault) ---
  const vpRef = useRef(vp);
  vpRef.current = vp;
  const setViewportRef = useRef(setViewport);
  setViewportRef.current = setViewport;

  // The mouse listeners below are DOM ones, not React's: the chat renders
  // into its tile through a portal from outside the canvas, so React events
  // from it never reach the canvas.

  // --- Pan: middle-click drag ---
  useEffect(() => {
    const el = containerRef.current as HTMLDivElement;
    const onMouseDown = (e: MouseEvent) => {
      if (e.button !== 1) return;
      e.preventDefault();
      isPanning.current = true;
      const start = vpRef.current;
      const startX = e.clientX - start.x;
      const startY = e.clientY - start.y;
      const onMouseMove = (ev: MouseEvent) => {
        setViewportRef.current(ev.clientX - startX, ev.clientY - startY, start.zoom);
      };
      const onMouseUp = () => {
        isPanning.current = false;
        document.removeEventListener("mousemove", onMouseMove);
        document.removeEventListener("mouseup", onMouseUp);
      };
      document.addEventListener("mousemove", onMouseMove);
      document.addEventListener("mouseup", onMouseUp);
    };
    el.addEventListener("mousedown", onMouseDown);
    return () => el.removeEventListener("mousedown", onMouseDown);
  }, []);

  // A click anywhere else on the canvas closes its add menu.
  useEffect(() => {
    const el = containerRef.current;
    if (!showAddMenu || !el) return;
    const onClick = (e: MouseEvent) => {
      if (!addMenuRef.current?.contains(e.target as Node)) setShowAddMenu(null);
    };
    el.addEventListener("click", onClick);
    return () => el.removeEventListener("click", onClick);
  }, [showAddMenu]);

  // Opening the Learn view brings the chat's tile and its dock into view,
  // zooming out if they don't fit.
  const dockTile = learnDock ? canvas.tiles.find((t) => (learnDock.tileId ? t.id === learnDock.tileId : t.panel === "chat")) : undefined;
  const dockedId = dockTile?.id;
  useEffect(() => {
    const chat = canvasRef.current.tiles.find((t) => t.id === dockedId);
    if (!chat) return;
    const rect = boxOf(containerRef);
    const v = vpRef.current;
    const w = chat.width * 2 + LEARN_DOCK_GAP;
    const left = chat.x * v.zoom + v.x;
    const top = chat.y * v.zoom + v.y;
    if (left >= 0 && top >= 0 && left + w * v.zoom <= rect.width && top + chat.height * v.zoom <= rect.height) return;
    const zoom = Math.max(MIN_ZOOM, Math.min(v.zoom, (rect.width * 0.95) / w, (rect.height * 0.95) / chat.height));
    setViewportRef.current((rect.width - w * zoom) / 2 - chat.x * zoom, (rect.height - chat.height * zoom) / 2 - chat.y * zoom, zoom);
  }, [dockedId]);

  useEffect(() => {
    const el = containerRef.current as HTMLDivElement;
    const handler = (e: WheelEvent) => {
      const v = vpRef.current;
      const insideTile = (e.target as HTMLElement).closest?.("[data-canvas-tile]");
      if (e.ctrlKey || e.metaKey) {
        e.preventDefault();
        const rect = el.getBoundingClientRect();
        const cursorX = e.clientX - rect.left;
        const cursorY = e.clientY - rect.top;
        const delta = -e.deltaY * 0.002;
        const newZoom = Math.min(MAX_ZOOM, Math.max(MIN_ZOOM, v.zoom * (1 + delta)));
        const scale = newZoom / v.zoom;
        setViewportRef.current(cursorX - (cursorX - v.x) * scale, cursorY - (cursorY - v.y) * scale, newZoom);
      } else if (!insideTile) {
        // Only pan when scrolling on the canvas background, not inside tiles.
        setViewportRef.current(v.x - e.deltaX, v.y - e.deltaY, v.zoom);
      }
    };
    el.addEventListener("wheel", handler, { passive: false });
    return () => el.removeEventListener("wheel", handler);
  }, []);

  // Singletons and exclusive groups already in use — grey out in add menus.
  const usedSingletons = new Set(canvas.tiles.map((t) => t.panel).filter((p) => (SINGLETON_PANELS as string[]).includes(p)));
  // If any panel in an exclusive group is used, mark all others in that group as used.
  for (const group of EXCLUSIVE_PANELS) {
    if (group.some((p) => usedSingletons.has(p))) {
      for (const p of group) usedSingletons.add(p);
    }
  }
  // Dot grid: scale spacing with zoom, offset with pan.
  const dotSpacing = DOT_SPACING * vp.zoom;
  const dotSize = Math.max(1, vp.zoom) * 1.5;
  const dotColor = colors.isDark ? "rgba(255,255,255,0.12)" : "rgba(0,0,0,0.12)";

  return (
    <div
      ref={containerRef}
      onDoubleClick={handleDoubleClick}
      style={{
        position: "relative",
        width: "100%",
        height: "100%",
        overflow: "hidden",
        backgroundColor: colors.isDark ? "rgba(0,0,0,0.3)" : "rgba(0,0,0,0.05)",
        backgroundImage: `radial-gradient(circle, ${dotColor} ${dotSize}px, transparent ${dotSize}px)`,
        backgroundSize: `${dotSpacing}px ${dotSpacing}px`,
        backgroundPosition: `${vp.x % dotSpacing}px ${vp.y % dotSpacing}px`,
        cursor: isPanning.current ? "grabbing" : "default",
      }}
    >
      {/* Empty state */}
      {canvas.tiles.length === 0 && !showAddMenu && (
        <div style={{ position: "absolute", inset: 0, display: "flex" }}>
          <EmptyLayoutPicker onAdd={(panel, meta) => handleAddTile(panel, undefined, meta)} hiddenPanels={hiddenPanels} />
        </div>
      )}

      {/* Transformed content layer */}
      <div
        style={{
          position: "absolute",
          left: 0,
          top: 0,
          transformOrigin: "0 0",
          transform: `translate(${vp.x}px, ${vp.y}px) scale(${vp.zoom})`,
        }}
      >
        {canvas.tiles.map((tile) => (
          <div key={tile.id} data-canvas-tile>
            <CanvasTile
              tile={tile}
              renderLeaf={renderLeaf}
              agentInfo={tile.panel === "docker-agent" ? agentInfoMap?.get(tile.id) : undefined}
              containerStats={containerStats}
              onMove={handleMoveTile}
              onResize={handleResizeTile}
              onBringToFront={handleBringToFront}
              onClose={handleCloseTile}
              onAddTile={handleAddTile}
              usedSingletons={usedSingletons}
              onToggleMaximize={handleToggleMaximize}
              isMaximized={maximizedId === tile.id}
              zoom={vp.zoom}
              hiddenPanels={hiddenPanels}
            />
          </div>
        ))}
        {learnDock && dockTile && (
          <CanvasLearnDock
            ref={learnDock.ref}
            chat={dockTile}
            zoom={vp.zoom}
            shown={learnDock.shown}
            ms={learnDock.ms}
            view={learnDock.view}
            running={learnDock.running}
            pane={learnDock.pane}
            onMove={handleMoveTile}
            onResize={handleResizeTile}
            onBringToFront={handleBringToFront}
          />
        )}
      </div>

      {/* Add tile menu */}
      {showAddMenu && (
        <div
          ref={addMenuRef}
          style={{
            position: "absolute",
            left: showAddMenu.x,
            top: showAddMenu.y,
            backgroundColor: colors.surface,
            border: `1px solid ${colors.border}`,
            borderRadius: 6,
            padding: 4,
            zIndex: 99999,
            boxShadow: "0 4px 12px rgba(0,0,0,0.2)",
          }}
        >
          {canvasAddRows(usedSingletons, pluginPanels, hiddenPanels).map((opt) => {
            const disabled = opt.disabled;
            return (
              <button
                key={opt.key}
                onClick={(e) => {
                  // A disabled button gets no click.
                  e.stopPropagation();
                  handleAddTile(opt.panel, undefined, opt.meta);
                }}
                disabled={disabled}
                style={{
                  display: "block",
                  width: "100%",
                  padding: "4px 12px",
                  background: "none",
                  border: "none",
                  color: disabled ? colors.textDim : colors.textLight,
                  opacity: disabled ? 0.4 : 1,
                  fontSize: 12,
                  textAlign: "left",
                  cursor: disabled ? "default" : "pointer",
                  borderRadius: 3,
                }}
                onMouseEnter={(e) => {
                  // A disabled button gets no mouseenter.
                  e.currentTarget.style.backgroundColor = "rgba(255,255,255,0.08)";
                }}
                onMouseLeave={(e) => {
                  e.currentTarget.style.backgroundColor = "transparent";
                }}
              >
                {opt.label}
              </button>
            );
          })}
        </div>
      )}

      {/* Minimap + zoom controls */}
      {canvas.tiles.length > 0 && (
        <CanvasMinimap
          tiles={canvas.tiles}
          viewport={vp}
          containerRef={containerRef}
          onPan={(x, y) => setViewport(x, y, vp.zoom)}
          onZoom={(newZoom) => {
            const rect = boxOf(containerRef);
            const cx = rect.width / 2;
            const cy = rect.height / 2;
            const scale = newZoom / vp.zoom;
            setViewport(cx - (cx - vp.x) * scale, cy - (cy - vp.y) * scale, newZoom);
          }}
        />
      )}
    </div>
  );
}

/** The box of a mounted element: for effects and event handlers, which run
 *  once it's mounted. */
function boxOf(ref: React.RefObject<HTMLDivElement | null>): DOMRect {
  return (ref.current as HTMLDivElement).getBoundingClientRect();
}

// --- Minimap ---

const MINIMAP_WIDTH = 160;
const MINIMAP_HEIGHT = 100;
const MINIMAP_PADDING = 8;

const PANEL_COLORS: Record<PanelType, string> = {
  chat: "#4a9eff",
  "chat-side": "#60a5fa",
  editor: "#a78bfa",
  "file-tree": "#a78bfa",
  memory: "#34d399",
  git: "#fbbf24",
  "docker-agent": "#f87171",
  "host-shell": "#94a3b8",
  "docker-shell": "#64748b",
  "docker-browser": "#fb923c",
  "host-browser": "#38bdf8",
  sessions: "#c084fc",
  playground: "#10b981",
  notes: "#f9a8d4",
  tasks: "#f59e0b",
  kanban: "#8b5cf6",
  workflows: "#818cf8",
  audit: "#ef4444",
  quality: "#22c55e",
  review: "#facc15",
  database: "#0ea5e9",
  plugin: "#2dd4bf",
};

function CanvasMinimap({
  tiles,
  viewport: vp,
  containerRef,
  onPan,
  onZoom,
}: {
  tiles: CanvasTileType[];
  viewport: { x: number; y: number; zoom: number };
  containerRef: React.RefObject<HTMLDivElement | null>;
  onPan: (x: number, y: number) => void;
  onZoom: (zoom: number) => void;
}) {
  const { colors } = useTheme();
  const minimapRef = useRef<HTMLDivElement>(null);

  // Compute world bounds of all tiles.
  const minX = Math.min(...tiles.map((t) => t.x));
  const minY = Math.min(...tiles.map((t) => t.y));
  const maxX = Math.max(...tiles.map((t) => t.x + t.width));
  const maxY = Math.max(...tiles.map((t) => t.y + t.height));

  // Include the visible viewport area in bounds.
  const rect = containerRef.current?.getBoundingClientRect();
  const vpWorldX = -vp.x / vp.zoom;
  const vpWorldY = -vp.y / vp.zoom;
  const vpWorldW = (rect?.width ?? 800) / vp.zoom;
  const vpWorldH = (rect?.height ?? 600) / vp.zoom;

  const worldMinX = Math.min(minX, vpWorldX);
  const worldMinY = Math.min(minY, vpWorldY);
  const worldMaxX = Math.max(maxX, vpWorldX + vpWorldW);
  const worldMaxY = Math.max(maxY, vpWorldY + vpWorldH);
  const worldW = worldMaxX - worldMinX || 1;
  const worldH = worldMaxY - worldMinY || 1;

  // Scale to fit minimap.
  const scale = Math.min(MINIMAP_WIDTH / worldW, MINIMAP_HEIGHT / worldH);
  const mapW = worldW * scale;
  const mapH = worldH * scale;

  // Map world coords to minimap coords.
  const toMinimap = (wx: number, wy: number) => ({
    x: (wx - worldMinX) * scale,
    y: (wy - worldMinY) * scale,
  });

  const vpMini = toMinimap(vpWorldX, vpWorldY);
  const vpMiniW = vpWorldW * scale;
  const vpMiniH = vpWorldH * scale;

  // Drag viewport rectangle to pan.
  const handleMouseDown = useCallback(
    (e: React.MouseEvent) => {
      e.preventDefault();
      e.stopPropagation();
      const startX = e.clientX;
      const startY = e.clientY;
      const startVpX = vp.x;
      const startVpY = vp.y;

      const onMouseMove = (ev: MouseEvent) => {
        const dx = (ev.clientX - startX) / scale;
        const dy = (ev.clientY - startY) / scale;
        onPan(startVpX - dx * vp.zoom, startVpY - dy * vp.zoom);
      };
      const onMouseUp = () => {
        document.removeEventListener("mousemove", onMouseMove);
        document.removeEventListener("mouseup", onMouseUp);
      };
      document.addEventListener("mousemove", onMouseMove);
      document.addEventListener("mouseup", onMouseUp);
    },
    [vp.x, vp.y, vp.zoom, scale, onPan],
  );

  // Click on minimap to jump viewport center.
  const handleClick = useCallback(
    (e: React.MouseEvent) => {
      const mmRect = boxOf(minimapRef);
      const clickX = e.clientX - mmRect.left;
      const clickY = e.clientY - mmRect.top;
      const worldClickX = clickX / scale + worldMinX;
      const worldClickY = clickY / scale + worldMinY;
      onPan(-(worldClickX - vpWorldW / 2) * vp.zoom, -(worldClickY - vpWorldH / 2) * vp.zoom);
    },
    [scale, worldMinX, worldMinY, vpWorldW, vpWorldH, vp.zoom, onPan],
  );

  const zoomBtnStyle: React.CSSProperties = {
    background: "none",
    border: "none",
    color: colors.textDim,
    cursor: "pointer",
    padding: "2px 6px",
    fontSize: 12,
    lineHeight: 1,
    fontWeight: 700,
  };

  return (
    <div style={{ position: "absolute", bottom: MINIMAP_PADDING, right: MINIMAP_PADDING, display: "flex", flexDirection: "column", alignItems: "flex-end", gap: 4 }}>
      {/* Minimap */}
      <div
        ref={minimapRef}
        onClick={handleClick}
        style={{
          width: mapW,
          height: mapH,
          backgroundColor: colors.isDark ? "rgba(0,0,0,0.6)" : "rgba(255,255,255,0.8)",
          border: `1px solid ${colors.border}`,
          borderRadius: 4,
          overflow: "hidden",
          cursor: "pointer",
          position: "relative",
        }}
      >
        {tiles.map((t) => {
          const pos = toMinimap(t.x, t.y);
          return (
            <div
              key={t.id}
              style={{
                position: "absolute",
                left: pos.x,
                top: pos.y,
                width: t.width * scale,
                height: t.height * scale,
                backgroundColor: PANEL_COLORS[t.panel] ?? colors.textDim,
                opacity: 0.6,
                borderRadius: 1,
              }}
            />
          );
        })}
        <div
          onMouseDown={handleMouseDown}
          onClick={(e) => e.stopPropagation()}
          style={{
            position: "absolute",
            left: vpMini.x,
            top: vpMini.y,
            width: vpMiniW,
            height: vpMiniH,
            border: `1.5px solid ${colors.active}`,
            backgroundColor: `${colors.active}22`,
            borderRadius: 2,
            cursor: "grab",
          }}
        />
      </div>
      {/* Zoom controls */}
      <div
        style={{
          display: "flex",
          alignItems: "center",
          gap: 2,
          backgroundColor: colors.isDark ? "rgba(0,0,0,0.6)" : "rgba(255,255,255,0.8)",
          border: `1px solid ${colors.border}`,
          borderRadius: 4,
          padding: "1px 2px",
        }}
      >
        <button
          onClick={(e) => {
            e.stopPropagation();
            onZoom(Math.max(MIN_ZOOM, vp.zoom / 1.2));
          }}
          title="Zoom out"
          style={zoomBtnStyle}
          onMouseEnter={(e) => {
            e.currentTarget.style.color = colors.textLight;
          }}
          onMouseLeave={(e) => {
            e.currentTarget.style.color = colors.textDim;
          }}
        >
          −
        </button>
        <span
          onClick={(e) => {
            e.stopPropagation();
            onZoom(1);
          }}
          title="Reset zoom"
          style={{ fontSize: 9, color: colors.textDim, cursor: "pointer", padding: "0 4px", minWidth: 28, textAlign: "center" }}
        >
          {Math.round(vp.zoom * 100)}%
        </span>
        <button
          onClick={(e) => {
            e.stopPropagation();
            onZoom(Math.min(MAX_ZOOM, vp.zoom * 1.2));
          }}
          title="Zoom in"
          style={zoomBtnStyle}
          onMouseEnter={(e) => {
            e.currentTarget.style.color = colors.textLight;
          }}
          onMouseLeave={(e) => {
            e.currentTarget.style.color = colors.textDim;
          }}
        >
          +
        </button>
      </div>
    </div>
  );
}
