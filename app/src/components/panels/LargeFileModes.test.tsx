import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ComponentProps } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { FileBytes, LineSearch } from "../../api/files";
import { ThemeProvider } from "../../ThemeContext";
import { formatHexRow } from "./hexView";
import { LargeFileModes } from "./LargeFileModes";

let shown: ComponentProps<typeof import("./LargeFileView").LargeFileView> | null = null;
const mounts = vi.fn();
vi.mock("./LargeFileView", async () => {
  const { useEffect } = await import("react");
  return {
    LargeFileView: (props: ComponentProps<typeof import("./LargeFileView").LargeFileView>) => {
      shown = props;
      useEffect(() => mounts(props.view ?? "text"), []);
      return (
        <div data-testid="view">
          {props.view ?? "text"}
          {props.toolbar}
        </div>
      );
    },
  };
});

const state = { pathKey: "0:a.bin", line: null, seq: 1 };
const found: LineSearch = { found: true, line: 2, total_lines: 9 };
const spec = { query: "x", regexp: false, caseSensitive: false, wholeWord: false };

const renderModes = (onOpenDatabase?: () => void) => {
  const props = {
    readLines: vi.fn(async () => ({ size: 1, total_lines: 1, start: 0, end: 1, text: "s\n" })),
    searchLines: vi.fn(async () => found),
    readBytes: vi.fn(async (offset: number): Promise<FileBytes> => ({ size: 20, offset, data: Uint8Array.from([0x41]) })),
    searchBytes: vi.fn(async () => ({ found: true, offset: 17, size: 20 })),
  };
  render(
    <ThemeProvider initialTheme="dark">
      <LargeFileModes relPath="a.bin" state={state} {...props} onOpenDatabase={onOpenDatabase} />
    </ThemeProvider>,
  );
  return props;
};

const pressed = (name: string) => screen.getByRole("button", { name }).getAttribute("aria-pressed");

describe("LargeFileModes", () => {
  beforeEach(() => mounts.mockClear());

  it("shows a file's lines, with no binary views to switch", async () => {
    const props = renderModes();
    expect(screen.getByTestId("view").textContent).toBe("text");
    expect(screen.queryByRole("group", { name: "Binary view" })).toBeNull();
    expect(shown!.relPath).toBe("a.bin");
    expect(shown!.state).toBe(state);
    await shown!.read(3, 4);
    expect(props.readLines).toHaveBeenCalledWith(3, 4);
    await expect(shown!.search(spec, 5, true, 0)).resolves.toBe(found);
    expect(props.searchLines).toHaveBeenCalledWith(spec, 5, true);
  });

  it("shows a binary file as hex, switched to its strings and back", async () => {
    const props = renderModes();
    act(() => shown!.onBinary!());
    expect(screen.getByTestId("view").textContent).toContain("hex");
    expect(pressed("Hex")).toBe("true");
    expect(pressed("Strings")).toBe("false");
    await expect(shown!.read(1, 1)).resolves.toMatchObject({ start: 1, end: 2, total_lines: 2, text: `${formatHexRow(16, Uint8Array.from([0x41]), 8)}\n` });
    expect(props.readBytes).toHaveBeenCalledWith(16, 16);
    await expect(shown!.search(spec, 0, false, 0)).resolves.toMatchObject({ found: true, line: 1 });
    expect(props.searchBytes).toHaveBeenCalledWith({ query: "x", hex: false, caseSensitive: false }, 0, false);

    fireEvent.click(screen.getByRole("button", { name: "Strings" }));
    expect(screen.getByTestId("view").textContent).toContain("strings");
    expect(pressed("Strings")).toBe("true");
    await shown!.read(3, 4);
    expect(props.readLines).toHaveBeenCalledWith(3, 4, "strings");
    await shown!.search(spec, 5, false, 0);
    expect(props.searchLines).toHaveBeenCalledWith(spec, 5, false, "strings");

    fireEvent.click(screen.getByRole("button", { name: "Hex" }));
    expect(screen.getByTestId("view").textContent).toContain("hex");
    // Each view mounts afresh, to read its own lines.
    expect(mounts.mock.calls.map(([v]) => v)).toEqual(["text", "hex", "strings", "hex"]);
  });

  it("offers to open the file in the Database panel when asked to, as text or binary", () => {
    const open = vi.fn();
    renderModes(open);
    fireEvent.click(screen.getByTestId("editor-open-database"));
    act(() => shown!.onBinary!());
    fireEvent.click(screen.getByTestId("editor-open-database"));
    expect(open).toHaveBeenCalledTimes(2);
  });

  it("offers no Database button without a way to open one", () => {
    renderModes();
    expect(screen.queryByTestId("editor-open-database")).toBeNull();
    act(() => shown!.onBinary!());
    expect(screen.queryByTestId("editor-open-database")).toBeNull();
  });
});
