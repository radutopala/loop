import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { checkContainerFilesExist, checkFilesExist } from "../../api/files";
import { resetFileLinkCache } from "../../utils/fileLinks";
import { ContainerContext } from "./containerContext";
import { FileLink, type FileLinkOpenDetail } from "./FileLink";

vi.mock("../../api/files", () => ({ checkFilesExist: vi.fn(), checkContainerFilesExist: vi.fn() }));

const checkMock = vi.mocked(checkFilesExist);
const containerMock = vi.mocked(checkContainerFilesExist);

describe("FileLink", () => {
  beforeEach(() => {
    resetFileLinkCache();
    checkMock.mockReset();
    containerMock.mockReset();
  });
  afterEach(() => vi.restoreAllMocks());

  it("stays plain text for a path that isn't found", async () => {
    checkMock.mockResolvedValue([{ path: "nope.go", exists: false }]);
    render(<FileLink channelId="ch-1" raw="nope.go" line={null} />);
    expect(screen.getByText("nope.go").tagName).toBe("SPAN");
    await waitFor(() => expect(checkMock).toHaveBeenCalledWith("ch-1", ["nope.go"]));
    expect(screen.getByText("nope.go").tagName).toBe("SPAN");
  });

  it("becomes a link once the path is found, and opens it at its line", async () => {
    checkMock.mockResolvedValue([{ path: "src/a.go", exists: true, rel_path: "src/a.go", root_index: 1 }]);
    const opened = vi.fn();
    window.addEventListener("loop:open-file", opened);
    render(<FileLink channelId="ch-1" raw="src/a.go" line={12} />);
    const link = await screen.findByRole("link", { name: "src/a.go:12" });
    await userEvent.click(link);
    window.removeEventListener("loop:open-file", opened);
    const detail = (opened.mock.calls[0]![0] as CustomEvent<FileLinkOpenDetail>).detail;
    expect(detail).toEqual({ channelId: "ch-1", target: { rootIndex: 1, relPath: "src/a.go" }, line: 12 });
  });

  it("reads a range of lines and opens it to select them", async () => {
    checkMock.mockResolvedValue([{ path: "src/r.go", exists: true, rel_path: "src/r.go", root_index: 0 }]);
    const opened = vi.fn();
    window.addEventListener("loop:open-file", opened);
    render(<FileLink channelId="ch-1" raw="src/r.go" line={364} endLine={369} />);
    await userEvent.click(await screen.findByRole("link", { name: "src/r.go:364-369" }));
    window.removeEventListener("loop:open-file", opened);
    expect((opened.mock.calls[0]![0] as CustomEvent<FileLinkOpenDetail>).detail).toEqual({
      channelId: "ch-1",
      target: { rootIndex: 0, relPath: "src/r.go" },
      line: 364,
      endLine: 369,
    });
  });

  it("checks checkPath but reads its label", async () => {
    checkMock.mockResolvedValue([{ path: "/w/sub/a.go", exists: true, rel_path: "sub/a.go", root_index: 0 }]);
    render(<FileLink channelId="ch-1" raw="a.go" line={3} checkPath="/w/sub/a.go" label="the file" />);
    expect(await screen.findByRole("link", { name: "the file" })).toBeTruthy();
    expect(checkMock).toHaveBeenCalledWith("ch-1", ["/w/sub/a.go"]);
  });

  it("renders a path already found as a link at once and stops listening on unmount", async () => {
    checkMock.mockResolvedValue([{ path: "b.go", exists: true, rel_path: "b.go", root_index: 0 }]);
    const first = render(<FileLink channelId="ch-1" raw="b.go" line={null} />);
    await screen.findByRole("link", { name: "b.go" });
    first.unmount();
    render(<FileLink channelId="ch-1" raw="b.go" line={null} />);
    expect(screen.getByRole("link", { name: "b.go" })).toBeTruthy();
    expect(checkMock).toHaveBeenCalledOnce();
  });

  it("finds a path in the container its message ran in and opens it from there", async () => {
    checkMock.mockResolvedValue([{ path: "/tmp/x.output", exists: false }]);
    containerMock.mockResolvedValue([{ path: "/tmp/x.output", exists: true }]);
    const opened = vi.fn();
    window.addEventListener("loop:open-file", opened);
    render(
      <ContainerContext.Provider value="ctr-1">
        <FileLink channelId="ch-1" raw="/tmp/x.output" line={null} />
      </ContainerContext.Provider>,
    );
    await userEvent.click(await screen.findByRole("link", { name: "/tmp/x.output" }));
    window.removeEventListener("loop:open-file", opened);
    expect(containerMock).toHaveBeenCalledWith("ch-1", "ctr-1", ["/tmp/x.output"]);
    const detail = (opened.mock.calls[0]![0] as CustomEvent<FileLinkOpenDetail>).detail;
    expect(detail.target).toEqual({ rootIndex: 0, relPath: "/tmp/x.output", container: { id: "ctr-1", path: "/tmp/x.output" } });
  });
});
