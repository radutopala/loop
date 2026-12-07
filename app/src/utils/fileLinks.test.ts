import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { checkContainerFilesExist, checkFilesExist } from "../api/files";
import {
  codeSpanPath,
  commandDirs,
  findCandidatePaths,
  getValidationStatus,
  markdownFileTarget,
  pathInDir,
  requestValidation,
  resetFileLinkCache,
  retain,
  revalidateMissing,
  subscribe,
} from "./fileLinks";

vi.mock("../api/files", () => ({ checkFilesExist: vi.fn(), checkContainerFilesExist: vi.fn() }));

const raws = (text: string) => findCandidatePaths(text).map((c) => c.raw);

describe("findCandidatePaths", () => {
  it("detects a relative path with an extension", () => {
    const found = findCandidatePaths("see src/components/Foo.tsx for details");
    expect(found).toHaveLength(1);
    expect(found[0]).toMatchObject({ raw: "src/components/Foo.tsx", line: null, start: 4 });
    expect(found[0]!.length).toBe("src/components/Foo.tsx".length);
  });

  it("detects an absolute path", () => {
    expect(raws("open /Users/me/dev/loop/main.go now")).toEqual(["/Users/me/dev/loop/main.go"]);
  });

  it("parses a trailing :line suffix and reports the full matched length", () => {
    const found = findCandidatePaths("internal/api/server.go:142");
    expect(found).toHaveLength(1);
    expect(found[0]).toMatchObject({ raw: "internal/api/server.go", line: 142 });
    expect(found[0]!.length).toBe("internal/api/server.go:142".length);
  });

  it.each([
    ["a :N-M range", "see /w/src/adv.rs:364-369 now", 364, 369, "/w/src/adv.rs:364-369"],
    ["an :LN-LM range", "see /w/src/adv.rs:L3-L9.", 3, 9, "/w/src/adv.rs:L3-L9"],
    ["a single line", "see /w/src/adv.rs:7", 7, null, "/w/src/adv.rs:7"],
  ])("parses %s, keeping it in the match", (_name, text, line, endLine, token) => {
    const [c] = findCandidatePaths(text);
    expect(c).toMatchObject({ raw: "/w/src/adv.rs", line, endLine });
    expect(text.slice(c!.start, c!.start + c!.length)).toBe(token);
  });

  it("parses a trailing :L line suffix", () => {
    const found = findCandidatePaths("see app/src/a.ts:L499 now");
    expect(found[0]).toMatchObject({ raw: "app/src/a.ts", line: 499, length: "app/src/a.ts:L499".length });
  });

  it("requires at least two segments — does not match a bare domain", () => {
    expect(findCandidatePaths("visit example.com or foo.org")).toEqual([]);
  });

  it("skips paths embedded in http(s):// and file:// URLs", () => {
    expect(findCandidatePaths("https://example.com/path/file.ext")).toEqual([]);
    expect(findCandidatePaths("file:///etc/hosts.txt")).toEqual([]);
  });

  it("excludes trailing punctuation from the match", () => {
    expect(raws("edit src/foo.ts.")).toEqual(["src/foo.ts"]);
    expect(raws("(see src/foo.ts)")).toEqual(["src/foo.ts"]);
    expect(raws("files: a/b.ts, c/d.ts; done")).toEqual(["a/b.ts", "c/d.ts"]);
  });

  it("finds multiple paths and reports correct offsets", () => {
    const text = "a/one.ts then b/two.go";
    const found = findCandidatePaths(text);
    expect(found.map((c) => c.raw)).toEqual(["a/one.ts", "b/two.go"]);
    expect(text.slice(found[0]!.start, found[0]!.start + found[0]!.length)).toBe("a/one.ts");
    expect(text.slice(found[1]!.start, found[1]!.start + found[1]!.length)).toBe("b/two.go");
  });

  it("returns nothing for empty or path-free text", () => {
    expect(findCandidatePaths("")).toEqual([]);
    expect(findCandidatePaths("just some prose with no paths at all")).toEqual([]);
  });

  it("does not match a relative path without an extension", () => {
    expect(findCandidatePaths("src/components/index")).toEqual([]);
  });

  it("matches an absolute path of two or more segments without an extension", () => {
    expect(raws("wrote /tmp/out1202 and /tmp/claude-501/p/s/tasks/x.output")).toEqual(["/tmp/out1202", "/tmp/claude-501/p/s/tasks/x.output"]);
    expect(raws("see /tmp/out1202.")).toEqual(["/tmp/out1202"]);
    expect(findCandidatePaths("/tmp/out:12")[0]).toMatchObject({ raw: "/tmp/out", line: 12 });
  });

  it("doesn't match a one-segment absolute path, a dir with a trailing slash or a word pair", () => {
    expect(findCandidatePaths("in /tmp and /tmp/dir/ or and/or")).toEqual([]);
  });

  it("does not treat a decimal number as a path", () => {
    expect(findCandidatePaths("the value was 3.14 today")).toEqual([]);
  });

  it("ignores a non-numeric pseudo line suffix", () => {
    // `:abc` is not a line number, so it is not consumed and the boundary
    // lookahead prevents a partial match.
    const found = findCandidatePaths("src/foo.ts:abc");
    // Either no match (boundary) — assert it does not report a bogus line.
    for (const c of found) expect(c.line).toBeNull();
  });
});

describe("commandDirs", () => {
  it.each([
    ["cd /w/tree && cat a/b.txt", ["/w/tree"]],
    ["cd /w && cd sub/dir; ls", ["/w", "/w/sub/dir"]],
    ["cd /w/a/ && cd ../b", ["/w/a", "/w/b"]],
    ['cd "/w/with space" && ls', ["/w/with space"]],
    ["echo hi\ncd '/w/q'", ["/w/q"]],
    ["cd sub && ls", []],
    ["cd ~/x; cd $HOME/y", []],
    ["abcd /nope; echo cd /nope", []],
    ["cd /a && cd ..", ["/a", "/"]],
  ])("%s", (cmd, want) => {
    expect(commandDirs(cmd).map((d) => d.dir)).toEqual(want);
  });
});

describe("pathInDir", () => {
  const cmd = "cat x/a.md; cd /w/tree && cat memory/b.yaml ./c/d.json /abs/e.txt";
  const dirs = commandDirs(cmd);
  it.each([
    ["x/a.md", "x/a.md"],
    ["memory/b.yaml", "/w/tree/memory/b.yaml"],
    ["./c/d.json", "/w/tree/c/d.json"],
    ["/abs/e.txt", "/abs/e.txt"],
  ])("%s", (raw, want) => {
    expect(pathInDir(raw, cmd.indexOf(raw), dirs)).toBe(want);
  });
  it("climbs no higher than the root", () => {
    expect(pathInDir("../../../a/b.txt", 20, [{ end: 0, dir: "/w" }])).toBe("/a/b.txt");
  });
});

describe("revalidateMissing", () => {
  const exists = vi.mocked(checkFilesExist);
  const settle = async () => {
    await vi.advanceTimersByTimeAsync(100);
  };
  beforeEach(() => {
    vi.useFakeTimers();
    resetFileLinkCache();
    exists.mockReset();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("checks again a shown path that wasn't found, and only that one", async () => {
    exists.mockResolvedValueOnce([
      { path: "a/new.txt", exists: false },
      { path: "a/hidden.txt", exists: false },
      { path: "a/old.txt", exists: true, root_index: 0, rel_path: "a/old.txt" },
    ]);
    const release = retain("ch", "a/new.txt");
    retain("ch", "a/old.txt");
    retain("ch", "a/hidden.txt")();
    for (const p of ["a/new.txt", "a/hidden.txt", "a/old.txt"]) requestValidation("ch", p);
    await settle();
    expect(getValidationStatus("ch", "a/new.txt").kind).toBe("invalid");

    exists.mockResolvedValueOnce([{ path: "a/new.txt", exists: true, root_index: 0, rel_path: "a/new.txt" }]);
    revalidateMissing("ch");
    await settle();
    expect(exists).toHaveBeenLastCalledWith("ch", ["a/new.txt"]);
    expect(getValidationStatus("ch", "a/new.txt")).toEqual({ kind: "valid", target: { rootIndex: 0, relPath: "a/new.txt" } });
    expect(getValidationStatus("ch", "a/hidden.txt").kind).toBe("invalid");

    // Released, it isn't checked again.
    release();
    exists.mockClear();
    revalidateMissing("ch");
    revalidateMissing("other");
    await settle();
    expect(exists).not.toHaveBeenCalled();
  });

  it("keeps a path shown while any link still shows it", async () => {
    exists.mockResolvedValue([{ path: "a/x.txt", exists: false }]);
    const first = retain("ch", "a/x.txt");
    retain("ch", "a/x.txt");
    requestValidation("ch", "a/x.txt");
    await settle();
    first();
    revalidateMissing("ch");
    await settle();
    expect(exists).toHaveBeenCalledTimes(2);
  });
});

describe("validation cache", () => {
  const exists = vi.mocked(checkFilesExist);
  const settle = async () => {
    await vi.advanceTimersByTimeAsync(100);
  };
  beforeEach(() => {
    vi.useFakeTimers();
    resetFileLinkCache();
    exists.mockReset();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("reports unknown for a path never requested", () => {
    expect(getValidationStatus("ch", "a/never.txt")).toEqual({ kind: "unknown" });
  });

  it("batches requests, skips repeats and notifies subscribers until they unsubscribe", async () => {
    exists.mockResolvedValue([{ path: "a/b.txt", exists: true, root_index: 1, rel_path: "a/b.txt" }]);
    const listener = vi.fn();
    const unsubscribe = subscribe("ch", listener);
    requestValidation("ch", "a/b.txt");
    requestValidation("ch", "a/b.txt");
    expect(getValidationStatus("ch", "a/b.txt").kind).toBe("pending");
    await settle();
    expect(exists).toHaveBeenCalledTimes(1);
    expect(exists).toHaveBeenCalledWith("ch", ["a/b.txt"]);
    expect(listener).toHaveBeenCalledTimes(1);
    expect(getValidationStatus("ch", "a/b.txt")).toEqual({ kind: "valid", target: { rootIndex: 1, relPath: "a/b.txt" } });

    unsubscribe();
    requestValidation("ch", "a/c.txt");
    await settle();
    expect(listener).toHaveBeenCalledTimes(1);
  });

  it("marks the batch invalid when the check fails", async () => {
    exists.mockRejectedValue(new Error("down"));
    requestValidation("ch", "a/x.txt");
    requestValidation("ch", "a/y.txt");
    await settle();
    expect(getValidationStatus("ch", "a/x.txt").kind).toBe("invalid");
    expect(getValidationStatus("ch", "a/y.txt").kind).toBe("invalid");
  });

  it("checks more than a batch's worth of paths in successive batches", async () => {
    exists.mockImplementation(async (_ch, paths) => paths.map((path) => ({ path, exists: false })));
    for (let i = 0; i < 150; i++) requestValidation("ch", `d/f${i}.txt`);
    await settle();
    await settle();
    expect(exists).toHaveBeenCalledTimes(2);
    expect(exists.mock.calls[0]![1]).toHaveLength(100);
    expect(exists.mock.calls[1]![1]).toHaveLength(50);
    expect(getValidationStatus("ch", "d/f149.txt").kind).toBe("invalid");
  });

  it("does nothing on a flush after the channel's cache was dropped", async () => {
    requestValidation("ch", "a/x.txt");
    requestValidation("other", "a/x.txt");
    resetFileLinkCache("ch");
    await settle();
    expect(exists).toHaveBeenCalledTimes(1);
    expect(exists).toHaveBeenCalledWith("other", ["a/x.txt"]);
    expect(getValidationStatus("ch", "a/x.txt").kind).toBe("unknown");
  });

  it("tolerates releasing a shown path more than once", async () => {
    exists.mockResolvedValue([{ path: "a/x.txt", exists: false }]);
    const release = retain("ch", "a/x.txt");
    release();
    release();
    requestValidation("ch", "a/x.txt");
    await settle();
    exists.mockClear();
    revalidateMissing("ch");
    await settle();
    expect(exists).not.toHaveBeenCalled();
  });
});

describe("container paths", () => {
  const exists = vi.mocked(checkFilesExist);
  const inContainer = vi.mocked(checkContainerFilesExist);
  const settle = async () => {
    await vi.advanceTimersByTimeAsync(100);
  };
  beforeEach(() => {
    vi.useFakeTimers();
    resetFileLinkCache();
    exists.mockReset();
    inContainer.mockReset();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("looks an absolute path up in the roots first, then in the container", async () => {
    exists.mockResolvedValue([
      { path: "/repo/a.go", exists: true, root_index: 0, rel_path: "a.go" },
      { path: "/tmp/x.output", exists: false },
      { path: "/tmp/gone", exists: false },
      { path: "rel/b.go", exists: false },
    ]);
    inContainer.mockResolvedValue([
      { path: "/tmp/x.output", exists: true },
      { path: "/tmp/gone", exists: false },
    ]);
    for (const p of ["/repo/a.go", "/tmp/x.output", "/tmp/gone", "rel/b.go"]) requestValidation("ch", p, "ctr");
    requestValidation("ch", "/tmp/x.output");
    await settle();
    expect(exists).toHaveBeenCalledWith("ch", ["/repo/a.go", "/tmp/x.output", "/tmp/gone", "rel/b.go"]);
    expect(inContainer).toHaveBeenCalledTimes(1);
    expect(inContainer).toHaveBeenCalledWith("ch", "ctr", ["/tmp/x.output", "/tmp/gone"]);
    expect(getValidationStatus("ch", "/repo/a.go", "ctr")).toEqual({ kind: "valid", target: { rootIndex: 0, relPath: "a.go" } });
    expect(getValidationStatus("ch", "/tmp/x.output", "ctr")).toEqual({
      kind: "valid",
      target: { rootIndex: 0, relPath: "/tmp/x.output", container: { id: "ctr", path: "/tmp/x.output" } },
    });
    expect(getValidationStatus("ch", "/tmp/gone", "ctr").kind).toBe("invalid");
    expect(getValidationStatus("ch", "rel/b.go", "ctr").kind).toBe("invalid");
    // The same path with no container is cached apart.
    expect(getValidationStatus("ch", "/tmp/x.output").kind).toBe("invalid");
  });

  it("checks each container once, and still checks them when the roots' check fails", async () => {
    exists.mockRejectedValue(new Error("down"));
    inContainer.mockImplementation(async (_ch, ctr, paths) => paths.map((path) => ({ path, exists: ctr === "c1" })));
    requestValidation("ch", "/tmp/a", "c1");
    requestValidation("ch", "/tmp/b", "c1");
    requestValidation("ch", "/tmp/a", "c2");
    await settle();
    expect(inContainer).toHaveBeenCalledTimes(2);
    expect(getValidationStatus("ch", "/tmp/a", "c1").kind).toBe("valid");
    expect(getValidationStatus("ch", "/tmp/b", "c1").kind).toBe("valid");
    expect(getValidationStatus("ch", "/tmp/a", "c2").kind).toBe("invalid");
  });

  it("leaves a gone container's paths plain text", async () => {
    exists.mockResolvedValue([]);
    inContainer.mockRejectedValue(new Error("container not found"));
    requestValidation("ch", "/tmp/a", "ctr");
    await settle();
    expect(getValidationStatus("ch", "/tmp/a", "ctr").kind).toBe("invalid");
  });

  it("checks a shown container path again when it wasn't found", async () => {
    exists.mockResolvedValue([]);
    inContainer.mockResolvedValueOnce([{ path: "/tmp/a", exists: false }]);
    const release = retain("ch", "/tmp/a", "ctr");
    requestValidation("ch", "/tmp/a", "ctr");
    await settle();
    expect(getValidationStatus("ch", "/tmp/a", "ctr").kind).toBe("invalid");

    inContainer.mockResolvedValueOnce([{ path: "/tmp/a", exists: true }]);
    revalidateMissing("ch");
    await settle();
    expect(inContainer).toHaveBeenLastCalledWith("ch", "ctr", ["/tmp/a"]);
    expect(getValidationStatus("ch", "/tmp/a", "ctr").kind).toBe("valid");
    release();
  });
});

describe("codeSpanPath", () => {
  it.each([
    ["a bare file name", "README.md", { path: "README.md", line: null }],
    ["a relative path", "src/a.ts", { path: "src/a.ts", line: null }],
    ["an absolute path", "/r/a.go", { path: "/r/a.go", line: null }],
    ["a line suffix", "src/a.ts:12", { path: "src/a.ts", line: 12 }],
    ["a line and column suffix", "src/a.ts:12:3", { path: "src/a.ts", line: 12 }],
    ["an :L line suffix", "bubbles.tsx:L145", { path: "bubbles.tsx", line: 145 }],
    ["surrounding spaces", " a.ts ", { path: "a.ts", line: null }],
    ["no file for a command", "make test", null],
    ["no file for a name without an extension", "Makefile", null],
    ["no file for a directory", "src/", null],
    ["no file for a home path", "~/a.md", null],
  ])("gives %s", (_name, code, want) => {
    expect(codeSpanPath(code)).toEqual(want);
  });
});

describe("markdownFileTarget", () => {
  it.each([
    ["an absolute path, its line from the label", "/r/internal/config.go", "internal/config.go:119", { path: "/r/internal/config.go", line: 119 }],
    ["a relative path without a line", "src/a.ts", "a.ts", { path: "src/a.ts", line: null }],
    ["a line suffix", "src/a.ts:12", "a.ts", { path: "src/a.ts", line: 12 }],
    ["a line and column suffix", "src/a.ts:12:4", "a.ts", { path: "src/a.ts", line: 12 }],
    ["a #L anchor", "src/a.ts#L7", "a.ts:9", { path: "src/a.ts", line: 7 }],
    ["a #L range", "src/a.ts#L7-L9", "a.ts", { path: "src/a.ts", line: 7 }],
    ["a file URL", "file:///r/a%20b.ts", "a b.ts", { path: "/r/a b.ts", line: null }],
    ["a label with line and column", "src/a.ts", "a.ts:3:1", { path: "src/a.ts", line: 3 }],
    ["no file for a web link", "https://example.com/a.ts", "a.ts", null],
    ["no file for a loop link", "loop://channel/c1", "chat", null],
    ["no file for an anchor", "#usage", "usage", null],
    ["no file for an empty href", " ", "x", null],
    ["no file for a malformed file URL", "file:///r/%E0", "x", null],
  ])("gives %s", (_name, href, label, want) => {
    expect(markdownFileTarget(href, label)).toEqual(want);
  });
});
