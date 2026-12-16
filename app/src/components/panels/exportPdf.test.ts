// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { apiFetch } from "../../api/api";
import { exportMarkdownPdf, pdfTitle, renderPdf, saveBlob } from "./exportPdf";

vi.mock("../../api/api", () => ({
  apiFetch: vi.fn(),
  getApiUrl: () => "http://daemon",
}));

describe("pdfTitle", () => {
  it.each([
    ["docs/notes.md", "notes"],
    ["README.md", "README"],
    ["a/b.c.mdx", "b.c"],
    [".notes", ".notes"],
    ["plain", "plain"],
  ])("%s → %s", (path, want) => {
    expect(pdfTitle(path)).toBe(want);
  });
});

describe("renderPdf", () => {
  beforeEach(() => vi.mocked(apiFetch).mockReset());

  it("posts the name and HTML, and returns the PDF", async () => {
    vi.mocked(apiFetch).mockResolvedValue(new Response("%PDF-1.4", { headers: { "Content-Type": "application/pdf" } }));
    const blob = await renderPdf("notes", "<h1>Notes</h1>");
    expect(await blob.text()).toBe("%PDF-1.4");
    const [url, init] = vi.mocked(apiFetch).mock.calls[0]!;
    expect(url).toBe("http://daemon/api/pdf");
    expect(init!.method).toBe("POST");
    expect(init!.headers).toEqual({ "Content-Type": "application/json" });
    expect(JSON.parse(init!.body as string)).toEqual({ name: "notes", html: "<h1>Notes</h1>" });
  });

  it.each([
    ["the server's message", new Response("chrome down\n", { status: 502, statusText: "Bad Gateway" }), "chrome down"],
    ["the status without one", new Response("", { status: 501, statusText: "Not Implemented" }), "Not Implemented"],
  ])("fails with %s", async (_, res, want) => {
    vi.mocked(apiFetch).mockResolvedValue(res);
    await expect(renderPdf("n", "")).rejects.toThrow(want);
  });
});

describe("saveBlob", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("downloads the blob under the name, then lets its URL go", () => {
    vi.useFakeTimers();
    const create = vi.fn(() => "blob:pdf");
    const revoke = vi.fn();
    Object.assign(URL, { createObjectURL: create, revokeObjectURL: revoke });
    let clicked: HTMLAnchorElement | null = null;
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
      clicked = this;
      expect(this.isConnected).toBe(true);
    });
    const blob = new Blob(["%PDF"]);
    saveBlob(blob, "notes.pdf");
    expect(create).toHaveBeenCalledWith(blob);
    expect(clicked!.href).toBe("blob:pdf");
    expect(clicked!.download).toBe("notes.pdf");
    expect(clicked!.isConnected).toBe(false);
    expect(revoke).not.toHaveBeenCalled();
    vi.runAllTimers();
    expect(revoke).toHaveBeenCalledWith("blob:pdf");
  });
});

describe("exportMarkdownPdf", () => {
  afterEach(() => vi.restoreAllMocks());

  it("saves the file's preview as <name>.pdf", async () => {
    vi.mocked(apiFetch).mockResolvedValue(new Response("%PDF"));
    Object.assign(URL, { createObjectURL: () => "blob:x", revokeObjectURL: () => {} });
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    await exportMarkdownPdf("docs/notes.md", "<p>x</p>");
    expect(JSON.parse(vi.mocked(apiFetch).mock.calls.at(-1)![1]!.body as string).name).toBe("notes");
    expect((click.mock.contexts[0] as HTMLAnchorElement).download).toBe("notes.pdf");
  });

  it("saves nothing when the export fails", async () => {
    vi.mocked(apiFetch).mockResolvedValue(new Response("no", { status: 502 }));
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click");
    await expect(exportMarkdownPdf("a.md", "")).rejects.toThrow("no");
    expect(click).not.toHaveBeenCalled();
  });
});
