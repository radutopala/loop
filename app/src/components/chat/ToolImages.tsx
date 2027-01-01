import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { fetchToolImage } from "../../api/toolImages";
import { useTheme } from "../../ThemeContext";

const THUMB_HEIGHT = 160;

/** The images a tool returned, such as a screenshot, as thumbnails that open
 *  larger on a click. */
export function ToolImages({ channelId, names, onGone }: { channelId: string; names: string[]; onGone: () => void }) {
  return (
    <div style={{ display: "flex", flexWrap: "wrap", gap: 8, marginLeft: 22, marginTop: 4, maxWidth: "100%" }}>
      {names.map((name, i) => (
        <ToolImage key={`${i}-${name}`} channelId={channelId} name={name} onGone={onGone} />
      ))}
    </div>
  );
}

/** One thumbnail. It loads once it scrolls near, in a box as tall as the
 *  image will be so the chat doesn't jump. One that can't be loaded, such as
 *  an old one the daemon deleted, shows nothing and calls onGone. */
function ToolImage({ channelId, name, onGone }: { channelId: string; name: string; onGone: () => void }) {
  const { colors } = useTheme();
  const boxRef = useRef<HTMLButtonElement>(null);
  const [near, setNear] = useState(false);
  const [url, setUrl] = useState("");
  const [gone, setGone] = useState(false);
  const [open, setOpen] = useState(false);
  const onGoneRef = useRef(onGone);
  onGoneRef.current = onGone;

  useEffect(() => {
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) setNear(true);
      },
      { rootMargin: "400px" },
    );
    observer.observe(boxRef.current!);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (!near) return;
    let objectUrl = "";
    let left = false;
    fetchToolImage(channelId, name).then(
      (blob) => {
        if (left) return;
        objectUrl = URL.createObjectURL(blob);
        setUrl(objectUrl);
      },
      () => {
        if (left) return;
        setGone(true);
        onGoneRef.current();
      },
    );
    return () => {
      left = true;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [near, channelId, name]);

  if (gone) return null;
  return (
    <>
      <button
        ref={boxRef}
        type="button"
        data-testid="tool-image"
        aria-label="Open image"
        disabled={!url}
        onClick={() => setOpen(true)}
        style={{
          height: THUMB_HEIGHT,
          minWidth: url ? 0 : THUMB_HEIGHT,
          maxWidth: "100%",
          padding: 0,
          border: `1px solid ${colors.border}`,
          borderRadius: 6,
          overflow: "hidden",
          backgroundColor: colors.surface,
          cursor: url ? "zoom-in" : "default",
        }}
      >
        {url && <img src={url} alt="Tool result" style={{ display: "block", height: "100%", maxWidth: "100%", objectFit: "contain" }} />}
      </button>
      {open && <ImageViewer url={url} onClose={() => setOpen(false)} />}
    </>
  );
}

/** An image over the whole window. Esc or a click closes it. */
function ImageViewer({ url, onClose }: { url: string; onClose: () => void }) {
  const { colors } = useTheme();
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault();
      onCloseRef.current();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
  return createPortal(
    <div
      data-testid="tool-image-viewer"
      role="dialog"
      aria-label="Image"
      onClick={onClose}
      style={{ position: "fixed", inset: 0, zIndex: 1000, display: "flex", alignItems: "center", justifyContent: "center", backgroundColor: colors.overlay, cursor: "zoom-out" }}
    >
      <img src={url} alt="Tool result, full size" style={{ maxWidth: "95vw", maxHeight: "95vh", objectFit: "contain" }} />
    </div>,
    document.body,
  );
}
