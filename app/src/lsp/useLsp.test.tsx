import { act, renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULT_EDITOR_CONFIG, type EditorConfig, type RootEntry } from "../api/files";
import type { LspStatus } from "../api/lsp";
import { asWebSocket, FakeSocket } from "../test/lsp-fake-socket";
import { LspConnection, LspConnections } from "./connection";
import { directoriesUpTo, lspActivity, lspDocumentLanguage, lspLanguage, tabForServerPath, tabServerPath, type UseLspOptions, useLsp, workspaceFolders } from "./useLsp";

const ROOTS: RootEntry[] = [
  { index: 0, path: "/proj", name: "proj" },
  { index: 1, path: "/proj/vendor/lib", name: "lib" },
  { index: 2, path: "/other", name: "other" },
];

const config = (over: Partial<EditorConfig> = {}): EditorConfig => ({ ...DEFAULT_EDITOR_CONFIG, ...over });

describe("lspLanguage", () => {
  it.each([
    ["main.go", {}, "go"],
    ["a/b.py", {}, "python"],
    ["stubs.pyi", {}, "python"],
    ["lib.rs", {}, "rust"],
    ["main.blood", {}, "blood"],
    ["main.blood", { language_servers: { blood: false } }, null],
    ["app.ts", {}, "typescript"],
    ["lib/types.mts", {}, "typescript"],
    ["web/App.tsx", {}, "typescript"],
    ["scripts/build.mjs", {}, "typescript"],
    ["web/Button.jsx", {}, "typescript"],
    ["app.ts", { language_servers: { typescript: false } }, null],
    ["Makefile", {}, null],
    ["README.md", {}, null],
    ["main.go", { code_intelligence: false }, null],
    ["main.go", { language_servers: { go: false } }, null],
    ["main.go", { language_servers: { rust: false } }, "go"],
  ])("%s with %o is %s", (name, over, want) => {
    expect(lspLanguage(name, config(over))).toBe(want);
  });
});

describe("lspDocumentLanguage", () => {
  it.each([
    ["/p/a.ts", "typescript", "typescript"],
    ["/p/a.d.ts", "typescript", "typescript"],
    ["/p/App.tsx", "typescript", "typescriptreact"],
    ["/p/a.js", "typescript", "javascript"],
    ["/p/a.MJS", "typescript", "javascript"],
    ["/p/a.cjs", "typescript", "javascript"],
    ["/p/Button.jsx", "typescript", "javascriptreact"],
    ["/p/main.go", "go", "go"],
    ["/p/lib.rs", "rust", "rust"],
    ["/p/main.blood", "blood", "blood"],
  ])("opens %s on the %s server as %s", (path, language, want) => {
    expect(lspDocumentLanguage(path, language)).toBe(want);
  });
});

describe("lspActivity", () => {
  it.each([
    [null, null, null],
    ["idle", null, null],
    ["connecting", null, "Starting gopls…"],
    ["connecting", { title: "Loading" }, "Starting gopls…"],
    ["ready", null, null],
    ["ready", { title: "Loading packages" }, "gopls: Loading packages"],
    ["ready", { title: "Indexing", message: "3/10", percentage: 29.6 }, "gopls: Indexing · 3/10 (30%)"],
    ["ready", { title: "Indexing", percentage: 0 }, "gopls: Indexing (0%)"],
    ["exited", { title: "Loading" }, null],
  ] as const)("in %s with %o says %s", (state, progress, want) => {
    expect(lspActivity("gopls", state, progress)).toBe(want);
  });
});

describe("tab paths", () => {
  it.each([
    ["0:cmd/main.go", "sh-1", "/proj/cmd/main.go"],
    ["1:x.go", null, "/proj/vendor/lib/x.go"],
    ["2:y.go", null, "/other/y.go"],
    ["9:z.go", null, null],
    ["ctr:sh-1:/usr/local/go/src/fmt/print.go", "sh-1", "/usr/local/go/src/fmt/print.go"],
    ["ctr:ag-1:/usr/local/go/src/fmt/print.go", "sh-1", null],
  ])("the server sees %s as %s", (tab, container, want) => {
    expect(tabServerPath(tab, ROOTS, container)).toBe(want);
  });

  it.each([
    ["/proj", ROOTS, ["/proj", "/other"]],
    ["/proj", [], ["/proj"]],
    ["/proj", [...ROOTS, { index: 3, path: "/other/sub", name: "sub" }, { index: 4, path: "/projector", name: "projector" }], ["/proj", "/other", "/projector"]],
    ["/proj/app", ROOTS, ["/proj/app", "/proj", "/other"]],
  ] as const)("the servers of %s with roots %o have the folders %o", (rootPath, roots, want) => {
    expect(workspaceFolders(rootPath, [...roots])).toEqual(want);
  });

  it.each([
    ["/proj/main.blood", "/proj", ["/proj"]],
    ["/proj/a/b/main.blood", "/proj", ["/proj/a/b", "/proj/a", "/proj"]],
  ])("the directories of %s up to %s are %o", (file, dir, want) => {
    expect(directoriesUpTo(file, dir)).toEqual(want);
  });

  it.each([
    ["/proj/main.go", "sh-1", "0:main.go"],
    ["/proj/vendor/lib/x.go", null, "1:x.go"],
    ["/projector/a.go", "sh-1", "ctr:sh-1:/projector/a.go"],
    ["/root/go/pkg/mod/m@v1/a.go", null, null],
  ])("the server's %s opens as %s", (path, container, want) => {
    expect(tabForServerPath(path, ROOTS, container)).toBe(want);
  });
});

describe("useLsp", () => {
  let sockets: FakeSocket[];
  let status: LspStatus;
  let conns: LspConnections;
  let made: LspConnection[];
  let openFile: ReturnType<typeof vi.fn<(tab: string) => void>>;
  const navRecord = () => {};

  beforeEach(() => {
    sockets = [];
    made = [];
    status = { languages: {}, container_id: "sh-1" };
    openFile = vi.fn<(tab: string) => void>();
    conns = new LspConnections((deps) => {
      const c = new LspConnection({
        ...deps,
        openSocket: () => {
          const s = new FakeSocket();
          sockets.push(s);
          return asWebSocket(s);
        },
        fetchStatus: async () => status,
      });
      made.push(c);
      return c;
    });
  });

  const render = (over: Partial<UseLspOptions> = {}) =>
    renderHook(
      (props: Partial<UseLspOptions>) => useLsp({ channelId: "ch-1", rootPath: "/proj", roots: ROOTS, config: config(), selectedPath: "0:main.go", openFile, navRecord, connections: conns, ...props }),
      { initialProps: over },
    );

  const start = async (conn: LspConnection) => {
    await act(async () => {
      conn.ensure();
      const s = sockets.at(-1)!;
      s.open();
      const init = s.messages().find((m) => m.method === "initialize")!;
      s.receive(JSON.stringify({ jsonrpc: "2.0", id: init.id, result: { capabilities: {} } }));
      for (let i = 0; i < 10; i++) await Promise.resolve();
    });
  };

  it("has nothing for no file or a file without a server", () => {
    const { result, rerender } = render({ selectedPath: null });
    expect(result.current).toEqual({ extension: null, connection: null, state: null, activity: null });
    rerender({ selectedPath: "0:README.md" });
    expect(result.current.connection).toBeNull();
    expect(made).toHaveLength(0);
  });

  it("gives a project file its server and follows the server's state", async () => {
    const { result } = render();
    const conn = result.current.connection!;
    expect(conn.language).toBe("go");
    expect(conn.rootPath).toBe("/proj");
    expect(conn.folders).toEqual(["/proj", "/other"]);
    expect(result.current.state).toBe("idle");
    expect(result.current.activity).toBeNull();
    expect(result.current.extension).not.toBeNull();
    await start(conn);
    expect(result.current.state).toBe("ready");
    expect(result.current.activity).toBeNull();
    act(() => sockets[0]!.receive(JSON.stringify({ jsonrpc: "2.0", method: "$/progress", params: { token: 1, value: { kind: "begin", title: "Loading packages" } } })));
    expect(result.current.activity).toBe("gopls: Loading packages");
  });

  it("gives a file in the server's container code intelligence once its id is known", async () => {
    const { result, rerender } = render();
    const conn = result.current.connection!;
    rerender({ selectedPath: "ctr:sh-1:/usr/local/go/src/fmt/print.go" });
    expect(result.current.extension).toBeNull();
    await start(conn);
    expect(conn.containerId).toBe("sh-1");
    expect(result.current.extension).not.toBeNull();
  });

  describe("a server that takes one project", () => {
    const withFiles = (...present: string[]) => vi.fn(async (_channel: string, paths: string[]) => paths.map((path) => ({ path, exists: present.includes(path) })));
    const settle = () => act(async () => {});

    it.each([
      ["its package's directory", ["/proj/hello/package.blood", "/proj/package.blood"], "0:hello/src/main.blood", "/proj/hello"],
      ["the workspace over a nearer package", ["/proj/ws/app/package.blood", "/proj/ws/workspace.blood"], "0:ws/app/main.blood", "/proj/ws"],
      ["a package at the channel's directory", ["/proj/package.blood"], "0:main.blood", "/proj"],
      ["a package in an extra directory", ["/other/lib/package.blood"], "2:lib/x.blood", "/other/lib"],
      ["the channel's directory with no package", [], "0:a/main.blood", "/proj"],
    ])("is rooted at %s", async (_name, present, selectedPath, want) => {
      const filesExist = withFiles(...present);
      const { result } = render({ selectedPath, filesExist });
      expect(result.current.connection).toBeNull();
      await settle();
      expect(result.current.connection!.rootPath).toBe(want);
      expect(result.current.connection!.folders).toEqual([want]);
      expect(result.current.extension).not.toBeNull();
      expect(filesExist).toHaveBeenCalledTimes(1);
    });

    it("is rooted at the channel's directory when the lookup fails", async () => {
      const { result } = render({ selectedPath: "0:a/main.blood", filesExist: vi.fn().mockRejectedValue(new Error("offline")) });
      await settle();
      expect(result.current.connection!.rootPath).toBe("/proj");
    });

    it("waits for the channel's directories", async () => {
      const filesExist = withFiles("/proj/a/package.blood");
      const { result, rerender } = render({ selectedPath: "0:a/main.blood", roots: [], filesExist });
      await settle();
      expect(result.current.connection).toBeNull();
      expect(filesExist).not.toHaveBeenCalled();
      rerender({ selectedPath: "0:a/main.blood", roots: ROOTS, filesExist });
      await settle();
      expect(result.current.connection!.rootPath).toBe("/proj/a");
    });

    it("runs one per project, and keeps it for a file in its container", async () => {
      const filesExist = withFiles("/proj/a/package.blood", "/proj/b/package.blood");
      const { result, rerender } = render({ selectedPath: "0:a/main.blood", filesExist });
      await settle();
      const a = result.current.connection!;
      const dispose = vi.spyOn(a, "dispose");
      rerender({ selectedPath: "ctr:sh-1:/usr/local/blood/std/io.blood", filesExist });
      expect(result.current.connection).toBe(a);
      rerender({ selectedPath: "0:b/main.blood", filesExist });
      expect(result.current.connection).toBeNull();
      await settle();
      expect(result.current.connection!.rootPath).toBe("/proj/b");
      rerender({ selectedPath: "0:a/other.blood", filesExist });
      await settle();
      expect(result.current.connection).toBe(a);
      expect(dispose).not.toHaveBeenCalled();
    });

    it("takes the channel's directory for a container file shown first", () => {
      const { result } = render({ selectedPath: "ctr:sh-1:/usr/local/blood/std/io.blood", filesExist: withFiles() });
      expect(result.current.connection!.rootPath).toBe("/proj");
    });

    it("drops a lookup for a file no longer shown", async () => {
      const answers: Array<() => void> = [];
      const filesExist = vi.fn(
        (_channel: string, paths: string[]) =>
          new Promise<{ path: string; exists: boolean }[]>((resolve) => answers.push(() => resolve(paths.map((path) => ({ path, exists: path.endsWith("/package.blood") }))))),
      );
      const { result, rerender } = render({ selectedPath: "0:a/main.blood", filesExist });
      rerender({ selectedPath: "0:b/main.blood", filesExist });
      await act(async () => answers[1]!());
      await act(async () => answers[0]!());
      expect(result.current.connection!.rootPath).toBe("/proj/b");
      expect(made).toHaveLength(1);
    });
  });

  it("opens the files the server points to in tabs", () => {
    const { result } = render();
    const ws = result.current.connection!.client.workspace as unknown as { display: (path: string) => boolean };
    expect(ws.display("/proj/vendor/lib/x.go")).toBe(true);
    expect(openFile).toHaveBeenCalledWith("1:x.go");
    expect(ws.display("/root/go/pkg/mod/a.go")).toBe(false);
    expect(openFile).toHaveBeenCalledTimes(1);
  });

  it("stops the channel's servers when the last editor goes", () => {
    const first = render();
    const second = render();
    const conn = first.result.current.connection!;
    expect(second.result.current.connection).toBe(conn);
    const dispose = vi.spyOn(conn, "dispose");
    first.unmount();
    expect(dispose).not.toHaveBeenCalled();
    second.unmount();
    expect(dispose).toHaveBeenCalled();
  });

  it("uses the shared connections by default", () => {
    const { result, unmount } = renderHook(() => useLsp({ channelId: "ch-default", rootPath: "/proj", roots: ROOTS, config: config(), selectedPath: null, openFile, navRecord }));
    expect(result.current.connection).toBeNull();
    unmount();
  });
});
