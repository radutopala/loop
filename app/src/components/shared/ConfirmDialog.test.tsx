import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { darkColors } from "../../theme";
import { ConfirmDialog, type ConfirmOptions, useConfirm } from "./ConfirmDialog";

const css = (c: string) => {
  const el = document.createElement("div");
  el.style.color = c;
  return el.style.color;
};

describe("ConfirmDialog", () => {
  it("shows the question and its detail, with OK focused", () => {
    render(<ConfirmDialog title="Go on?" message={"line one\nline two"} onClose={vi.fn()} />);
    const dialog = screen.getByRole("alertdialog", { name: "Go on?" });
    expect(dialog.textContent).toContain("line one\nline two");
    expect(screen.getByTestId("confirm-dialog-ok").textContent).toBe("OK");
    expect(document.activeElement).toBe(screen.getByTestId("confirm-dialog-ok"));
  });

  it("paints a dangerous confirm red, under its own label", () => {
    render(<ConfirmDialog title="Delete?" confirmLabel="Delete" danger onClose={vi.fn()} />);
    const ok = screen.getByTestId("confirm-dialog-ok");
    expect(ok.textContent).toBe("Delete");
    expect(ok.style.color).toBe(css(darkColors.dangerText));
  });

  it.each([
    ["OK", () => fireEvent.click(screen.getByTestId("confirm-dialog-ok")), true],
    ["Cancel", () => fireEvent.click(screen.getByTestId("confirm-dialog-cancel")), false],
    ["Escape", () => fireEvent.keyDown(window, { key: "Escape" }), false],
    ["a click on the backdrop", () => fireEvent.mouseDown(screen.getByTestId("confirm-dialog-backdrop")), false],
  ] as const)("answers %s with %s", (_name, act, ok) => {
    const onClose = vi.fn();
    render(<ConfirmDialog title="Go on?" onClose={onClose} />);
    act();
    expect(onClose).toHaveBeenCalledExactlyOnceWith(ok);
  });

  it("ignores other keys and clicks inside the card", () => {
    const onClose = vi.fn();
    render(<ConfirmDialog title="Go on?" onClose={onClose} />);
    fireEvent.keyDown(window, { key: "a" });
    fireEvent.mouseDown(screen.getByTestId("confirm-dialog"));
    expect(onClose).not.toHaveBeenCalled();
  });
});

function Asker({ onAnswer, opts }: { onAnswer: (ok: boolean) => void; opts: ConfirmOptions }) {
  const [confirm, dialog] = useConfirm();
  return (
    <>
      <button type="button" data-testid="ask" onClick={() => confirm(opts).then(onAnswer)} />
      {dialog}
    </>
  );
}

describe("useConfirm", () => {
  it("resolves with the answer and closes", async () => {
    const onAnswer = vi.fn();
    render(<Asker onAnswer={onAnswer} opts={{ title: "Go on?", message: "detail", confirmLabel: "Yes", danger: true }} />);
    expect(screen.queryByRole("alertdialog")).toBeNull();
    fireEvent.click(screen.getByTestId("ask"));
    expect(screen.getByRole("alertdialog").textContent).toContain("detail");
    await act(async () => fireEvent.click(screen.getByTestId("confirm-dialog-ok")));
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(true);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("answers an open question no when asked again", async () => {
    const onAnswer = vi.fn();
    render(<Asker onAnswer={onAnswer} opts={{ title: "Go on?" }} />);
    fireEvent.click(screen.getByTestId("ask"));
    await act(async () => fireEvent.click(screen.getByTestId("ask")));
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(false);
    await act(async () => fireEvent.click(screen.getByTestId("confirm-dialog-ok")));
    expect(onAnswer).toHaveBeenLastCalledWith(true);
  });

  it("answers no when unmounted mid-question", async () => {
    const onAnswer = vi.fn();
    const { unmount } = render(<Asker onAnswer={onAnswer} opts={{ title: "Go on?" }} />);
    fireEvent.click(screen.getByTestId("ask"));
    await act(async () => unmount());
    expect(onAnswer).toHaveBeenCalledExactlyOnceWith(false);
  });

  it("does nothing on unmount with no question open", () => {
    const onAnswer = vi.fn();
    const { unmount } = render(<Asker onAnswer={onAnswer} opts={{ title: "Go on?" }} />);
    unmount();
    expect(onAnswer).not.toHaveBeenCalled();
  });
});
