import { type ReactNode, useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";

export interface ConfirmOptions {
  /** The question, in bold. */
  title: string;
  /** More detail under it; newlines are kept. */
  message?: string;
  /** The confirming button's label. Default "OK". */
  confirmLabel?: string;
  /** Paint the confirming button red, for something that can't be undone. */
  danger?: boolean;
}

/**
 * ConfirmDialog is the in-app stand-in for window.confirm: a modal card over
 * the whole window. Enter or the confirming button says yes; Escape, Cancel or
 * a click on the backdrop says no.
 */
export function ConfirmDialog({ title, message, confirmLabel = "OK", danger = false, onClose }: ConfirmOptions & { onClose: (ok: boolean) => void }) {
  const { colors } = useTheme();
  const okRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    okRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        onClose(false);
      }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [onClose]);

  const button: React.CSSProperties = {
    cursor: "pointer",
    padding: "5px 14px",
    fontSize: 12,
    fontFamily: fonts.sans,
    borderRadius: 6,
  };
  return createPortal(
    <div
      data-testid="confirm-dialog-backdrop"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose(false);
      }}
      style={{
        position: "fixed",
        inset: 0,
        display: "flex",
        alignItems: "center",
        justifyContent: "center",
        backgroundColor: "rgba(0,0,0,0.5)",
        padding: 12,
        zIndex: 10000,
      }}
    >
      <div
        role="alertdialog"
        aria-modal="true"
        aria-label={title}
        data-testid="confirm-dialog"
        style={{
          width: 420,
          maxWidth: "100%",
          backgroundColor: colors.surface,
          border: `1px solid ${colors.border}`,
          borderRadius: 12,
          padding: 20,
          boxShadow: `0 8px 24px ${colors.shadow}`,
          color: colors.textLight,
          fontFamily: fonts.sans,
          fontSize: 13,
        }}
      >
        <div style={{ fontWeight: 600, marginBottom: message ? 8 : 0 }}>{title}</div>
        {message && <div style={{ color: colors.textMuted, whiteSpace: "pre-wrap", lineHeight: 1.5 }}>{message}</div>}
        <div style={{ display: "flex", justifyContent: "flex-end", gap: 8, marginTop: 18 }}>
          <button
            type="button"
            data-testid="confirm-dialog-cancel"
            onClick={() => onClose(false)}
            style={{ ...button, background: "none", border: `1px solid ${colors.border}`, color: colors.textDim }}
          >
            Cancel
          </button>
          <button
            ref={okRef}
            type="button"
            data-testid="confirm-dialog-ok"
            onClick={() => onClose(true)}
            style={
              danger
                ? { ...button, background: colors.dangerBg, border: `1px solid ${colors.dangerText}`, color: colors.dangerText }
                : { ...button, background: colors.pillActiveBg, border: `1px solid ${colors.pillActiveBg}`, color: colors.pillActiveText }
            }
          >
            {confirmLabel}
          </button>
        </div>
      </div>
    </div>,
    document.body,
  );
}

/**
 * useConfirm gives a component an awaitable confirm: `await confirm({...})`
 * is true when the user confirms. Render the returned dialog anywhere in the
 * component; it portals itself over the window. A second ask while one is
 * open answers the first with no.
 */
export function useConfirm(): [(opts: ConfirmOptions) => Promise<boolean>, ReactNode] {
  const [pending, setPending] = useState<(ConfirmOptions & { resolve: (ok: boolean) => void }) | null>(null);
  const pendingRef = useRef(pending);
  pendingRef.current = pending;

  // An unmount mid-question answers no, so the caller's await never hangs.
  useEffect(() => () => pendingRef.current?.resolve(false), []);

  const confirm = useCallback(
    (opts: ConfirmOptions) =>
      new Promise<boolean>((resolve) => {
        pendingRef.current?.resolve(false);
        setPending({ ...opts, resolve });
      }),
    [],
  );
  const onClose = useCallback((ok: boolean) => {
    pendingRef.current?.resolve(ok);
    setPending(null);
  }, []);

  const dialog = pending ? <ConfirmDialog title={pending.title} message={pending.message} confirmLabel={pending.confirmLabel} danger={pending.danger} onClose={onClose} /> : null;
  return [confirm, dialog];
}
