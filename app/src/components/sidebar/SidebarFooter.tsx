import { useRef, useState } from "react";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import type { ImageBuildStatusData, ImageUpdateAvailableData, UpdateStatus } from "../../types";
import { ImageFailuresDialog } from "./ImageFailuresDialog";
import { InfoPopup } from "./InfoPopup";

interface SidebarFooterProps {
  updateStatus?: UpdateStatus | null;
  onDownloadUpdate?: () => void;
  onInstallUpdate?: () => void;
  imageBuildStatus?: ImageBuildStatusData | null;
  imageUpdateAvailable?: ImageUpdateAvailableData | null;
  onRebuildImage?: () => void;
  onOpenSettings?: () => void;
  onOpenTasks?: () => void;
  onOpenContainers?: () => void;
  onOpenReadme?: () => void;
  onOpenWorkflows?: () => void;
  onOpenShares?: () => void;
  shareCount?: number;
}

export function SidebarFooter({
  updateStatus,
  onDownloadUpdate,
  onInstallUpdate,
  imageBuildStatus,
  imageUpdateAvailable,
  onRebuildImage,
  onOpenSettings,
  onOpenTasks,
  onOpenContainers,
  onOpenReadme,
  onOpenWorkflows,
  onOpenShares,
  shareCount,
}: SidebarFooterProps) {
  const { colors } = useTheme();
  // Project images are built after the agent image, which "completed" is
  // about, so a build goes on as long as images are listed.
  const buildingImages = imageBuildStatus?.images ?? [];
  const failedImages = imageBuildStatus?.failed ?? [];
  const [failuresOpen, setFailuresOpen] = useState(false);
  const building = imageBuildStatus?.state === "building" || buildingImages.length > 0;

  const footerBtnStyle: React.CSSProperties = {
    display: "flex",
    alignItems: "center",
    gap: 8,
    width: "100%",
    background: "none",
    border: "none",
    color: colors.textDim,
    cursor: "pointer",
    padding: "6px 8px",
    fontSize: 12,
    borderRadius: 6,
    fontFamily: "inherit",
  };

  return (
    <div style={{ padding: "8px 12px", borderTop: `1px solid ${colors.border}`, display: "flex", flexDirection: "column", gap: 2, flexShrink: 0 }}>
      {updateStatus?.available && (
        <button
          onClick={updateStatus.downloaded ? onInstallUpdate : updateStatus.downloading ? undefined : onDownloadUpdate}
          disabled={updateStatus.downloading}
          style={{
            ...footerBtnStyle,
            color: updateStatus.downloaded ? colors.active : updateStatus.downloading ? colors.textDim : colors.active,
            cursor: updateStatus.downloading ? "default" : "pointer",
          }}
          // React skips onMouseEnter on a disabled button, so this never runs while downloading.
          onMouseEnter={(e) => {
            e.currentTarget.style.backgroundColor = colors.hoverBg;
          }}
          onMouseLeave={(e) => {
            e.currentTarget.style.backgroundColor = "transparent";
          }}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
            <polyline points="7 10 12 15 17 10" />
            <line x1="12" y1="15" x2="12" y2="3" />
          </svg>
          {updateStatus.downloaded
            ? "Restart to update"
            : updateStatus.error
              ? "Update failed — click to retry"
              : updateStatus.downloading
                ? "Downloading..."
                : `Update available${updateStatus.version ? ` v${updateStatus.version}` : ""}`}
        </button>
      )}
      {building && (
        <ImageBuildRow
          style={{ ...footerBtnStyle, color: colors.warning, cursor: "default" }}
          label={imageBuildStatus?.state === "building" ? "Building image..." : `Building ${buildingImages.length} project image${buildingImages.length === 1 ? "" : "s"}...`}
          images={buildingImages}
        />
      )}
      {imageBuildStatus?.state === "failed" && (
        <div
          style={{
            ...footerBtnStyle,
            color: colors.error,
            cursor: "default",
          }}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <circle cx="12" cy="12" r="10" />
            <line x1="15" y1="9" x2="9" y2="15" />
            <line x1="9" y1="9" x2="15" y2="15" />
          </svg>
          Image build failed
        </div>
      )}
      {failedImages.length > 0 && (
        <button
          data-testid="image-build-failures"
          onClick={() => setFailuresOpen(true)}
          style={{ ...footerBtnStyle, color: colors.error, textAlign: "left" }}
          onMouseEnter={(e) => {
            e.currentTarget.style.backgroundColor = colors.hoverBg;
          }}
          onMouseLeave={(e) => {
            e.currentTarget.style.backgroundColor = "transparent";
          }}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <circle cx="12" cy="12" r="10" />
            <line x1="12" y1="8" x2="12" y2="12" />
            <line x1="12" y1="16" x2="12.01" y2="16" />
          </svg>
          {failedImages.length} project image{failedImages.length === 1 ? "" : "s"} failed to build
        </button>
      )}
      {failuresOpen && <ImageFailuresDialog failed={failedImages} onClose={() => setFailuresOpen(false)} />}
      {imageUpdateAvailable && !building && imageBuildStatus?.state !== "failed" && (
        <button
          onClick={onRebuildImage}
          style={{
            ...footerBtnStyle,
            color: colors.active,
          }}
          onMouseEnter={(e) => {
            e.currentTarget.style.backgroundColor = colors.hoverBg;
          }}
          onMouseLeave={(e) => {
            e.currentTarget.style.backgroundColor = "transparent";
          }}
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
            <polyline points="7 10 12 15 17 10" />
            <line x1="12" y1="15" x2="12" y2="3" />
          </svg>
          Claude update available
        </button>
      )}
      <button
        data-testid="sidebar-settings-btn"
        onClick={onOpenSettings}
        style={footerBtnStyle}
        onMouseEnter={(e) => {
          e.currentTarget.style.backgroundColor = colors.hoverBg;
          e.currentTarget.style.color = colors.textLight;
        }}
        onMouseLeave={(e) => {
          e.currentTarget.style.backgroundColor = "transparent";
          e.currentTarget.style.color = colors.textDim;
        }}
      >
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z" />
          <circle cx="12" cy="12" r="3" />
        </svg>
        Settings
      </button>
      <button
        data-testid="sidebar-tasks-btn"
        onClick={onOpenTasks}
        style={footerBtnStyle}
        onMouseEnter={(e) => {
          e.currentTarget.style.backgroundColor = colors.hoverBg;
          e.currentTarget.style.color = colors.textLight;
        }}
        onMouseLeave={(e) => {
          e.currentTarget.style.backgroundColor = "transparent";
          e.currentTarget.style.color = colors.textDim;
        }}
      >
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <circle cx="12" cy="12" r="10" />
          <polyline points="12 6 12 12 16 14" />
        </svg>
        Tasks
      </button>
      <button
        data-testid="sidebar-workflows-btn"
        onClick={onOpenWorkflows}
        style={footerBtnStyle}
        onMouseEnter={(e) => {
          e.currentTarget.style.backgroundColor = colors.hoverBg;
          e.currentTarget.style.color = colors.textLight;
        }}
        onMouseLeave={(e) => {
          e.currentTarget.style.backgroundColor = "transparent";
          e.currentTarget.style.color = colors.textDim;
        }}
      >
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <circle cx="5" cy="6" r="2" />
          <circle cx="12" cy="12" r="2" />
          <circle cx="19" cy="6" r="2" />
          <circle cx="12" cy="18" r="2" />
          <line x1="5" y1="8" x2="12" y2="10" />
          <line x1="19" y1="8" x2="12" y2="10" />
          <line x1="12" y1="14" x2="12" y2="16" />
        </svg>
        Workflows
      </button>
      <button
        data-testid="sidebar-shares-btn"
        onClick={onOpenShares}
        style={footerBtnStyle}
        onMouseEnter={(e) => {
          e.currentTarget.style.backgroundColor = colors.hoverBg;
          e.currentTarget.style.color = colors.textLight;
        }}
        onMouseLeave={(e) => {
          e.currentTarget.style.backgroundColor = "transparent";
          e.currentTarget.style.color = colors.textDim;
        }}
      >
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <circle cx="18" cy="5" r="3" />
          <circle cx="6" cy="12" r="3" />
          <circle cx="18" cy="19" r="3" />
          <line x1="8.59" y1="13.51" x2="15.42" y2="17.49" />
          <line x1="15.41" y1="6.51" x2="8.59" y2="10.49" />
        </svg>
        Playground Shares
        {(shareCount ?? 0) > 0 && (
          <span
            data-testid="sidebar-shares-count"
            title={`${shareCount} playground${shareCount === 1 ? "" : "s"} publicly shared`}
            style={{
              marginLeft: "auto",
              backgroundColor: colors.error,
              color: colors.white,
              fontSize: 10,
              fontWeight: 700,
              lineHeight: 1,
              minWidth: 16,
              height: 16,
              padding: "0 5px",
              borderRadius: 8,
              display: "inline-flex",
              alignItems: "center",
              justifyContent: "center",
            }}
          >
            {shareCount}
          </span>
        )}
      </button>
      <button
        onClick={onOpenContainers}
        style={footerBtnStyle}
        onMouseEnter={(e) => {
          e.currentTarget.style.backgroundColor = colors.hoverBg;
          e.currentTarget.style.color = colors.textLight;
        }}
        onMouseLeave={(e) => {
          e.currentTarget.style.backgroundColor = "transparent";
          e.currentTarget.style.color = colors.textDim;
        }}
      >
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z" />
          <polyline points="3.27 6.96 12 12.01 20.73 6.96" />
          <line x1="12" y1="22.08" x2="12" y2="12" />
        </svg>
        Containers
      </button>
      <button
        onClick={onOpenReadme}
        style={footerBtnStyle}
        onMouseEnter={(e) => {
          e.currentTarget.style.backgroundColor = colors.hoverBg;
          e.currentTarget.style.color = colors.textLight;
        }}
        onMouseLeave={(e) => {
          e.currentTarget.style.backgroundColor = "transparent";
          e.currentTarget.style.color = colors.textDim;
        }}
      >
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20" />
          <path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z" />
        </svg>
        README
      </button>
    </div>
  );
}

interface ImageBuildRowProps {
  style: React.CSSProperties;
  label: string;
  /** The images being built, listed in the popup the row shows on hover. */
  images: string[];
}

/** ImageBuildRow is the footer's build spinner; hovered, it lists the images being built. */
function ImageBuildRow({ style, label, images }: ImageBuildRowProps) {
  const { colors } = useTheme();
  const ref = useRef<HTMLDivElement>(null);
  const [hovered, setHovered] = useState(false);
  return (
    <div ref={ref} data-testid="image-build-status" style={style} onMouseEnter={() => setHovered(true)} onMouseLeave={() => setHovered(false)}>
      <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" style={{ animation: "spin 1s linear infinite" }}>
        <path d="M21 12a9 9 0 1 1-3-6.7" />
        <polyline points="21,3 21,9 15,9" />
      </svg>
      {label}
      {images.length > 0 && (
        <InfoPopup anchorRef={ref} hovered={hovered} testId="image-build-info" title={label}>
          {images.map((image) => (
            <div key={image} style={{ gridColumn: "1 / -1", color: colors.textLight, fontFamily: fonts.mono, fontSize: 12, overflowWrap: "anywhere" }}>
              {image}
            </div>
          ))}
        </InfoPopup>
      )}
    </div>
  );
}
