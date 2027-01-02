import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { getImageBuildLog } from "../../api/image";
import { useImageBuild } from "../../hooks/useImageBuild";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import type { ImageBuildFailure } from "../../types";
import { CopyButton } from "../shared/CopyButton";
import { ImageBuildActions } from "../shared/ImageBuildActions";

/**
 * The project images that failed to build: why, everything the build
 * printed, and a rebuild of each. An image stays listed while it's rebuilt,
 * and after, until the dialog closes. Esc, the close button or a click
 * outside closes it.
 */
export function ImageFailuresDialog({ failed, onClose }: { failed: ImageBuildFailure[]; onClose: () => void }) {
  const { colors } = useTheme();
  // Every failure seen while open, by image.
  const seen = useRef(new Map<string, ImageBuildFailure>());
  for (const f of failed) seen.current.set(f.image, f);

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
      data-testid="image-failures-backdrop"
      onClick={onClose}
      style={{ position: "fixed", inset: 0, zIndex: 1000, display: "flex", alignItems: "center", justifyContent: "center", backgroundColor: colors.overlay }}
    >
      <div
        data-testid="image-failures"
        role="dialog"
        aria-label="Project images that failed to build"
        onClick={(e) => e.stopPropagation()}
        style={{
          display: "flex",
          flexDirection: "column",
          width: "min(760px, 90vw)",
          maxHeight: "85vh",
          border: `1px solid ${colors.border}`,
          borderRadius: 8,
          overflow: "hidden",
          backgroundColor: colors.surface,
          boxShadow: "0 8px 32px rgba(0, 0, 0, 0.35)",
        }}
      >
        <div style={{ display: "flex", alignItems: "center", padding: "10px 14px", borderBottom: `1px solid ${colors.border}` }}>
          <span style={{ flex: 1, fontSize: 14, fontWeight: 600, color: colors.text }}>Project images that failed to build</span>
          <button
            type="button"
            data-testid="image-failures-close"
            aria-label="Close"
            onClick={onClose}
            style={{ width: 20, height: 20, padding: 0, background: "none", border: "none", borderRadius: 4, cursor: "pointer", color: colors.textDim, fontSize: 13 }}
          >
            ✕
          </button>
        </div>
        <div style={{ overflowY: "auto", minHeight: 0 }}>
          {[...seen.current.values()].map((f) => (
            <FailedImage key={f.image} last={f} onLeave={onClose} />
          ))}
        </div>
      </div>
    </div>,
    document.body,
  );
}

/** One image, with its last failure, which the image may have got past since. */
function FailedImage({ last, onLeave }: { last: ImageBuildFailure; onLeave: () => void }) {
  const { colors } = useTheme();
  const build = useImageBuild(last.image);
  return (
    <div data-testid="failed-image" style={{ display: "flex", flexDirection: "column", gap: 8, padding: "12px 14px", borderBottom: `1px solid ${colors.border}` }}>
      <div style={{ display: "flex", flexWrap: "wrap", alignItems: "baseline", gap: 8 }}>
        <span style={{ fontFamily: fonts.mono, fontSize: 13, fontWeight: 600, color: colors.text, overflowWrap: "anywhere" }}>{last.image}</span>
        <span style={{ fontSize: 11, color: colors.textDim }}>{new Date(last.failed_at).toLocaleString()}</span>
      </div>
      {build?.failure && (
        <>
          <div
            data-testid="failed-image-reason"
            style={{ fontFamily: fonts.mono, fontSize: 12, color: colors.error, whiteSpace: "pre-wrap", overflowWrap: "anywhere", maxHeight: 160, overflowY: "auto" }}
          >
            {last.reason}
          </div>
          {/* A refused build printed nothing. */}
          {!last.untrusted && <BuildLog key={last.failed_at} image={last.image} />}
        </>
      )}
      {/* Listed here without a failure, it was built since, whoever asked. */}
      {build && <ImageBuildActions build={{ ...build, rebuilt: !build.building && !build.failure }} onLeave={onLeave} />}
    </div>
  );
}

/** Everything the failed build printed, fetched when opened. */
function BuildLog({ image }: { image: string }) {
  const { colors } = useTheme();
  const [open, setOpen] = useState(false);
  const [log, setLog] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const toggle = () => {
    setOpen(!open);
    if (open || log !== null) return;
    setError(null);
    getImageBuildLog(image)
      .then(setLog)
      .catch((e) => setError((e as Error).message.trim()));
  };
  return (
    <div>
      <button
        type="button"
        data-testid="build-log-toggle"
        aria-expanded={open}
        onClick={toggle}
        style={{ padding: 0, background: "none", border: "none", color: colors.textDim, fontSize: 12, fontFamily: "inherit", cursor: "pointer", textDecoration: "underline" }}
      >
        {open ? "Hide the full output" : "Show the full output"}
      </button>
      {open && (
        <div style={{ position: "relative", marginTop: 6 }}>
          <pre
            data-testid="build-log"
            style={{
              margin: 0,
              padding: "8px 10px",
              maxHeight: 320,
              overflow: "auto",
              borderRadius: 6,
              backgroundColor: colors.bg,
              color: error ? colors.error : colors.text,
              fontFamily: fonts.mono,
              fontSize: 11,
              whiteSpace: "pre-wrap",
              overflowWrap: "anywhere",
            }}
          >
            {error ?? log ?? "Loading…"}
          </pre>
          {log !== null && <CopyButton text={log} visible title="Copy the output" style={{ position: "absolute", top: 6, right: 14 }} />}
        </div>
      )}
    </div>
  );
}
