import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { darkColors } from "../../theme";
import { ConfigHistoryFileList } from "./ConfigHistoryFileList";

const FILES = ["config.json", "auto-memory/MEMORY.md", "notes.md", "templates/daily.md", "templates/weekly.md"];

const rows = () => screen.queryAllByTestId("config-history-file").map((r) => r.dataset.file);
const row = (file: string) => screen.getAllByTestId("config-history-file").find((r) => r.dataset.file === file)!;
const dirs = () => screen.getAllByTestId("config-history-dir");
const search = () => screen.getByTestId("config-history-file-search") as HTMLInputElement;

function renderList() {
  const onSelect = vi.fn();
  const user = userEvent.setup();
  render(<ConfigHistoryFileList files={FILES} selected="config.json" colors={darkColors} onSelect={onSelect} />);
  return { onSelect, user };
}

describe("ConfigHistoryFileList", () => {
  const scrolled = vi.fn();
  const original = Element.prototype.scrollIntoView;

  beforeEach(() => {
    scrolled.mockClear();
    Element.prototype.scrollIntoView = function (this: HTMLElement) {
      scrolled(this.dataset.file);
    };
  });

  afterEach(() => {
    Element.prototype.scrollIntoView = original;
  });

  it("lists the files under their directories, those without one first", async () => {
    const { user, onSelect } = renderList();
    expect(rows()).toEqual(["config.json", "notes.md", "auto-memory/MEMORY.md", "templates/daily.md", "templates/weekly.md"]);
    expect(dirs().map((d) => d.textContent)).toEqual(["auto-memory1", "templates2"]);
    expect(row("templates/daily.md").textContent).toContain("daily.md");
    expect(row("config.json").getAttribute("aria-current")).toBe("true");
    await user.click(row("templates/daily.md"));
    expect(onSelect).toHaveBeenCalledWith("templates/daily.md");
  });

  it("highlights the row under the pointer", async () => {
    const { user } = renderList();
    const before = row("notes.md").style.background;
    await user.hover(row("notes.md"));
    expect(row("notes.md").style.background).not.toBe(before);
    await user.unhover(row("notes.md"));
    expect(row("notes.md").style.background).toBe(before);
  });

  it("collapses a directory, whose files a search still finds", async () => {
    const { user } = renderList();
    await user.click(dirs()[1]!);
    expect(dirs()[1]!.getAttribute("aria-expanded")).toBe("false");
    expect(rows()).toEqual(["config.json", "notes.md", "auto-memory/MEMORY.md"]);
    await user.type(search(), "WEEK temp");
    expect(rows()).toEqual(["templates/weekly.md"]);
    // The search keeps it open, so a click has nothing to collapse.
    expect(dirs()[0]!).toHaveProperty("disabled", true);
    await user.clear(search());
    expect(rows()).not.toContain("templates/weekly.md");
    await user.click(dirs()[1]!);
    expect(rows()).toContain("templates/weekly.md");
  });

  it("goes through the matches in listed order with the arrow keys and opens one with Enter", async () => {
    const { user, onSelect } = renderList();
    // Without a search there's nothing to go through or open.
    await user.type(search(), "{ArrowDown}{Enter}");
    expect(onSelect).not.toHaveBeenCalled();

    await user.type(search(), ".md");
    expect(rows()).toEqual(["notes.md", "auto-memory/MEMORY.md", "templates/daily.md", "templates/weekly.md"]);
    await user.keyboard("{ArrowDown}{ArrowDown}{Enter}");
    expect(scrolled).toHaveBeenLastCalledWith("templates/daily.md");
    expect(onSelect).toHaveBeenLastCalledWith("templates/daily.md");

    // Typing more starts again from the first match.
    await user.type(search(), " e");
    await user.keyboard("{Enter}");
    expect(onSelect).toHaveBeenLastCalledWith("notes.md");
  });

  describe("width", () => {
    const KEY = "loop-config-history-files-width";
    const list = () => screen.getByTestId("config-history-files");
    const handle = () => screen.getByTestId("config-history-files-resize");

    beforeEach(() => localStorage.removeItem(KEY));
    afterEach(() => {
      localStorage.removeItem(KEY);
      vi.restoreAllMocks();
    });

    it.each([
      ["320px by default", null, "320px"],
      ["the width kept", "410", "410px"],
      ["the default when the one kept is no number", "wide", "320px"],
      ["no less than the minimum", "20", "180px"],
      ["no more than the maximum", "5000", "600px"],
    ])("is %s", (_name, kept, want) => {
      if (kept) localStorage.setItem(KEY, kept);
      renderList();
      expect(list().style.width).toBe(want);
    });

    it.each([
      ["wider to the left", 1400, -100, "420px"],
      ["narrower to the right", 1400, 60, "260px"],
      ["down to the minimum", 1400, 900, "180px"],
      ["up to the maximum", 1400, -900, "600px"],
      ["up to half the panel", 900, -900, "450px"],
    ])("drags %s and keeps it", (_name, panel, dx, want) => {
      renderList();
      vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
        return { width: this === list() ? 320 : panel } as DOMRect;
      });
      fireEvent.mouseDown(handle(), { clientX: 1000 });
      fireEvent.mouseMove(document, { clientX: 1000 + dx });
      expect(list().style.width).toBe(want);
      fireEvent.mouseUp(document);
      // The drag is over, so the pointer no longer resizes.
      fireEvent.mouseMove(document, { clientX: 990 });
      expect(list().style.width).toBe(want);
      expect(`${localStorage.getItem(KEY)}px`).toBe(want);
    });

    it("shows the handle under the pointer and through a drag", () => {
      renderList();
      const bar = () => (handle().firstElementChild as HTMLElement).style.backgroundColor;
      expect(bar()).toBe("transparent");
      fireEvent.mouseEnter(handle());
      expect(bar()).not.toBe("transparent");
      fireEvent.mouseDown(handle());
      fireEvent.mouseLeave(handle());
      expect(bar()).not.toBe("transparent");
      fireEvent.mouseUp(document);
      expect(bar()).toBe("transparent");
    });
  });

  it("says when nothing matches, and Escape clears only the search", async () => {
    const { user, onSelect } = renderList();
    const onWindowKey = vi.fn();
    window.addEventListener("keydown", onWindowKey);
    await user.type(search(), "nope{Enter}");
    expect(screen.getByText("Nothing matches")).toBeTruthy();
    expect(onSelect).not.toHaveBeenCalled();
    onWindowKey.mockClear();
    fireEvent.keyDown(search(), { key: "Escape" });
    expect(search().value).toBe("");
    expect(onWindowKey).not.toHaveBeenCalled();
    // With no search, Escape is the settings' to close on.
    fireEvent.keyDown(search(), { key: "Escape" });
    expect(onWindowKey).toHaveBeenCalledOnce();
    window.removeEventListener("keydown", onWindowKey);
  });
});
