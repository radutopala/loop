import { beforeEach, describe, expect, it, vi } from "vitest";
import { createDir, fetchFiles, uploadFile } from "../../api/files";
import { dropDirKey, planTreeDrop, readDragSource, readDroppedItems, TREE_DRAG_TYPE, treeRowOf, uploadDropped } from "./fileTreeDrop";

vi.mock("../../api/files", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../api/files")>()),
  fetchFiles: vi.fn(),
  createDir: vi.fn(() => Promise.resolve()),
  uploadFile: vi.fn(() => Promise.resolve()),
}));

const el = (html: string) => {
  const host = document.createElement("div");
  host.innerHTML = html;
  return host.firstElementChild as HTMLElement;
};

describe("dropDirKey", () => {
  it.each([
    ["a root", '<button data-testid="file-tree-root" data-root="2"></button>', "2:"],
    ["a dir", '<button data-testid="file-tree-entry" data-path="0:src/lib" data-dir="true"></button>', "0:src/lib"],
    ["a nested file", '<button data-testid="file-tree-entry" data-path="1:src/a.ts"></button>', "1:src"],
    ["a top-level file", '<button data-testid="file-tree-entry" data-path="1:a.ts"></button>', "1:"],
  ])("lands a drop over %s", (_name, html, want) => {
    expect(dropDirKey(el(html))).toBe(want);
  });
});

describe("treeRowOf", () => {
  it("finds the row around a target, if any", () => {
    const row = el('<button data-testid="file-tree-entry" data-path="0:a"><span>a</span></button>');
    expect(treeRowOf(row.firstElementChild)).toBe(row);
    expect(treeRowOf(el("<div><span></span></div>"))).toBeNull();
    expect(treeRowOf(null)).toBeNull();
    expect(treeRowOf(window)).toBeNull();
  });
});

describe("readDragSource", () => {
  const dt = (raw: string) => ({ getData: (t: string) => (t === TREE_DRAG_TYPE ? raw : "") }) as unknown as DataTransfer;
  it.each([
    ["nothing", "", null],
    ["bad JSON", "{", null],
    ["no path", '{"isDir":true}', null],
    ["a file", '{"pathKey":"0:a"}', { pathKey: "0:a", isDir: false }],
    ["a dir", '{"pathKey":"0:d","isDir":true}', { pathKey: "0:d", isDir: true }],
  ])("reads %s", (_name, raw, want) => {
    expect(readDragSource(dt(raw))).toEqual(want);
  });
});

describe("planTreeDrop", () => {
  it.each([
    ["a file into a dir", { pathKey: "0:a.go", isDir: false }, "0:src", false, { kind: "move", to: "src/a.go" }],
    ["a file up to the root", { pathKey: "0:src/a.go", isDir: false }, "0:", false, { kind: "move", to: "a.go" }],
    ["a file where it is", { pathKey: "0:src/a.go", isDir: false }, "0:src", false, { kind: "none" }],
    ["a dir onto itself", { pathKey: "0:src", isDir: true }, "0:src", false, { kind: "none" }],
    ["a dir into its own dir", { pathKey: "0:src", isDir: true }, "0:src/lib", false, { kind: "error", message: "Can't move a folder into itself" }],
    ["a dir beside a same-prefix one", { pathKey: "0:src", isDir: true }, "0:srcx", false, { kind: "move", to: "srcx/src" }],
    ["a dir to the same path in another root", { pathKey: "0:src", isDir: true }, "1:src", false, { kind: "copy" }],
    ["a file with Alt held", { pathKey: "0:a.go", isDir: false }, "0:src", true, { kind: "copy" }],
  ])("plans %s", (_name, source, dest, copy, want) => {
    expect(planTreeDrop(source, dest, copy)).toEqual(want);
  });
});

// Desktop drops: entries as Chromium hands them out.
type FakeEntry = {
  name: string;
  isFile: boolean;
  file?: (ok: (f: File) => void, fail: (e: Error) => void) => void;
  createReader?: () => { readEntries: (ok: (b: FakeEntry[]) => void, fail: (e: Error) => void) => void };
};
const fileEntry = (name: string, fail?: Error): FakeEntry => ({
  name,
  isFile: true,
  file: (ok, no) => (fail ? no(fail) : ok(new File([name], name))),
});
// A dir hands out its children in batches of two, then an empty batch.
const dirEntry = (name: string, children: FakeEntry[]): FakeEntry => ({
  name,
  isFile: false,
  createReader: () => {
    let at = 0;
    return {
      readEntries: (ok) => {
        const batch = children.slice(at, at + 2);
        at += 2;
        ok(batch);
      },
    };
  },
});
const item = (entry: FakeEntry | null, file: File | null = null, kind = "file") => ({ kind, webkitGetAsEntry: () => entry, getAsFile: () => file });

describe("readDroppedItems", () => {
  it("walks dropped folders and takes loose files", async () => {
    const loose = new File(["x"], "loose.txt");
    const dt = {
      items: [item(dirEntry("pics", [fileEntry("a.png"), dirEntry("empty", []), fileEntry("b.png")])), item(fileEntry("note.md")), item(null, loose), item(null, null), { kind: "string" }],
    } as unknown as DataTransfer;
    const got = await readDroppedItems(dt);
    expect(got.dirs.sort()).toEqual(["pics", "pics/empty"]);
    expect(got.files.map((f) => f.path).sort()).toEqual(["loose.txt", "note.md", "pics/a.png", "pics/b.png"]);
    expect(got.files.find((f) => f.path === "loose.txt")!.file).toBe(loose);
  });

  it("works without webkitGetAsEntry", async () => {
    const f = new File(["x"], "x.txt");
    const got = await readDroppedItems({ items: [{ kind: "file", getAsFile: () => f }] } as unknown as DataTransfer);
    expect(got).toEqual({ files: [{ path: "x.txt", file: f }], dirs: [] });
  });

  it("fails when a file can't be read", async () => {
    const dt = { items: [item(fileEntry("x", new Error("gone")))] } as unknown as DataTransfer;
    await expect(readDroppedItems(dt)).rejects.toThrow("gone");
  });

  it("fails when a folder can't be listed", async () => {
    const broken: FakeEntry = { name: "d", isFile: false, createReader: () => ({ readEntries: (_ok, no) => no(new Error("denied")) }) };
    await expect(readDroppedItems({ items: [item(broken)] } as unknown as DataTransfer)).rejects.toThrow("denied");
  });
});

describe("uploadDropped", () => {
  const file = (name: string) => new File([name], name);
  beforeEach(() => {
    vi.mocked(fetchFiles).mockReset();
    vi.mocked(createDir).mockClear();
    vi.mocked(uploadFile).mockClear();
  });

  it("uploads into a dir, renaming the names taken there", async () => {
    vi.mocked(fetchFiles).mockResolvedValue([
      { name: "a.txt", type: "file" },
      { name: "a copy.txt", type: "file" },
      { name: "pics", type: "dir" },
    ]);
    const a = file("a.txt");
    const p = file("p.png");
    const key = await uploadDropped("ch", "1:src", {
      files: [
        { path: "a.txt", file: a },
        { path: "pics/p.png", file: p },
      ],
      dirs: ["pics", "pics/sub"],
    });
    expect(fetchFiles).toHaveBeenCalledWith("ch", "src", 1);
    expect(vi.mocked(createDir).mock.calls).toEqual([
      ["ch", "src/pics copy", 1],
      ["ch", "src/pics copy/sub", 1],
    ]);
    expect(vi.mocked(uploadFile).mock.calls).toEqual([
      ["ch", "src/a copy 2.txt", a, 1],
      ["ch", "src/pics copy/p.png", p, 1],
    ]);
    expect(key).toBe("1:src/a copy 2.txt");
  });

  it("uploads to a root, and makes nothing of an empty drop", async () => {
    vi.mocked(fetchFiles).mockResolvedValue([]);
    const f = file("x");
    expect(await uploadDropped("ch", "0:", { files: [{ path: "x", file: f }], dirs: [] })).toBe("0:x");
    expect(fetchFiles).toHaveBeenCalledWith("ch", ".", 0);
    expect(uploadFile).toHaveBeenCalledWith("ch", "x", f, 0);
    expect(await uploadDropped("ch", "0:", { files: [], dirs: [] })).toBeNull();
  });

  it("gives up renaming after the last suffix", async () => {
    const taken = [{ name: "x", type: "file" as const }, ...Array.from({ length: 100 }, (_, i) => ({ name: i === 0 ? "x copy" : `x copy ${i + 1}`, type: "file" as const }))];
    vi.mocked(fetchFiles).mockResolvedValue(taken);
    await uploadDropped("ch", "0:", { files: [{ path: "x", file: file("x") }], dirs: [] });
    expect(vi.mocked(uploadFile).mock.calls[0]![1]).toBe("x copy 100");
  });

  it("stops at a failed upload", async () => {
    vi.mocked(fetchFiles).mockResolvedValue([]);
    vi.mocked(uploadFile).mockRejectedValueOnce(new Error("file too large"));
    await expect(
      uploadDropped("ch", "0:", {
        files: [
          { path: "a", file: file("a") },
          { path: "b", file: file("b") },
        ],
        dirs: [],
      }),
    ).rejects.toThrow("file too large");
    expect(uploadFile).toHaveBeenCalledTimes(1);
  });
});
