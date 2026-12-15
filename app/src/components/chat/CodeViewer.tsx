import { useEffect } from "react";
import { createPortal } from "react-dom";
import { useTheme } from "../../ThemeContext";
import { CopyButton } from "../shared/CopyButton";

/** The two-arrows glyph marking a block's open-larger button. */
export const expandIcon = (
  <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
    <polyline points="15 3 21 3 21 9" />
    <polyline points="9 21 3 21 3 15" />
    <line x1="21" y1="3" x2="14" y2="10" />
    <line x1="3" y1="21" x2="10" y2="14" />
  </svg>
);

/**
 * A code block opened larger, over the whole window: its lines wrap rather
 * than scroll sideways, so a long one reads in full. Esc, the close button or
 * a click outside the panel closes it.
 */
export function CodeViewer({ body, info, codeStyle, onClose }: { body: string; info: string; codeStyle: React.CSSProperties; onClose: () => void }) {
  const { colors } = useTheme();
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  return createPortal(
    <div
      data-testid="code-viewer-backdrop"
      onClick={onClose}
      style={{ position: "fixed", inset: 0, zIndex: 1000, display: "flex", alignItems: "center", justifyContent: "center", backgroundColor: colors.overlay }}
    >
      <div
        data-testid="code-viewer"
        role="dialog"
        aria-label={info ? `${info} code` : "Code"}
        onClick={(e) => e.stopPropagation()}
        style={{
          display: "flex",
          flexDirection: "column",
          width: "90vw",
          maxHeight: "85vh",
          border: `1px solid ${colors.border}`,
          borderRadius: 8,
          overflow: "hidden",
          backgroundColor: colors.surface,
          boxShadow: "0 8px 32px rgba(0, 0, 0, 0.35)",
        }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: 4, padding: "4px 8px 4px 14px", borderBottom: `1px solid ${colors.border}` }}>
          <span style={{ flex: 1, fontSize: 11, color: colors.textDim }}>{info}</span>
          <CopyButton text={body} visible title="Copy as text" />
          <button
            type="button"
            data-testid="code-viewer-close"
            aria-label="Close"
            onClick={onClose}
            style={{ width: 20, height: 20, padding: 0, background: "none", border: "none", borderRadius: 4, cursor: "pointer", color: colors.textDim, fontSize: 13 }}
          >
            ✕
          </button>
        </div>
        <pre style={{ ...codeStyle, margin: 0, borderRadius: 0, flex: 1, minHeight: 0, whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>
          <code>{body}</code>
        </pre>
      </div>
    </div>,
    document.body,
  );
}
