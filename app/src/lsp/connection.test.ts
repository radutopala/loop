// @vitest-environment jsdom
import { EditorView } from "@codemirror/view";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LspStatus } from "../api/lsp";
import { asWebSocket, FakeSocket } from "../test/lsp-fake-socket";
import { LspConnection, type LspConnectionDeps, LspConnections, REQUEST_TIMEOUT_MS } from "./connection";
import { RereadClient } from "./rereadClient";

const flush = async () => {
  for (let i = 0; i < 5; i++) await Promise.resolve();
};

describe("LspConnection", () => {
  let sockets: FakeSocket[];
  let fetchStatus: ReturnType<typeof vi.fn<(id: string) => Promise<LspStatus>>>;
  let conn: LspConnection;
  let seen: string[];

  beforeEach(() => {
    sockets = [];
    fetchStatus = vi.fn<(id: string) => Promise<LspStatus>>(async () => ({ languages: { go: "available" }, container_id: "sh-1" }));
    conn = new LspConnection({
      channelId: "ch-1",
      language: "go",
      rootPath: "/proj",
      openSocket: (channelId, language) => {
        expect([channelId, language]).toEqual(["ch-1", "go"]);
        const s = new FakeSocket();
        sockets.push(s);
        return asWebSocket(s);
      },
      fetchStatus,
    });
    seen = [];
    conn.subscribe(() => seen.push(conn.state));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  /** Answers the latest socket's initialize request. */
  const initialize = async (s = sockets.at(-1)!, reply: object = { result: { capabilities: {} } }) => {
    s.open();
    const init = s.messages().find((m) => m.method === "initialize")!;
    expect(init.params).toMatchObject({ rootUri: "file:///proj" });
    s.receive(JSON.stringify({ jsonrpc: "2.0", id: init.id, ...reply }));
    await flush();
  };

  it("starts the server once an editor wants it and learns its container", async () => {
    expect(conn.language).toBe("go");
    expect(conn.rootPath).toBe("/proj");
    expect(conn.state).toBe("idle");
    conn.ensure();
    conn.ensure();
    expect(sockets).toHaveLength(1);
    expect(conn.state).toBe("connecting");

    await initialize();
    expect(conn.state).toBe("ready");
    expect(sockets[0]!.messages().map((m) => m.method)).toContain("initialized");
    // Servers without settings of Loop's get none.
    expect(sockets[0]!.messages().map((m) => m.method)).not.toContain("workspace/didChangeConfiguration");
    expect(fetchStatus).toHaveBeenCalledWith("ch-1");
    expect(conn.containerId).toBe("sh-1");
    expect(seen).toEqual(["connecting", "ready", "ready"]);
    conn.ensure();
    expect(sockets).toHaveLength(1);
  });

  describe("progress", () => {
    const progress = (s: FakeSocket, token: string | number, value: object) => s.receive(JSON.stringify({ jsonrpc: "2.0", method: "$/progress", params: { token, value } }));

    it("asks servers to report their work and answers their tokens itself", async () => {
      conn.ensure();
      await initialize();
      const s = sockets[0]!;
      expect(s.messages().find((m) => m.method === "initialize")!.params).toMatchObject({ capabilities: { window: { workDoneProgress: true } } });
      s.receive(JSON.stringify({ jsonrpc: "2.0", id: 7, method: "window/workDoneProgress/create", params: { token: "t" } }));
      expect(s.messages().filter((m) => m.id === 7)).toEqual([{ jsonrpc: "2.0", id: 7, result: null }]);
    });

    it("answers the server's ask for its workspace folders", async () => {
      conn.ensure();
      await initialize();
      const s = sockets[0]!;
      s.receive(JSON.stringify({ jsonrpc: "2.0", id: 9, method: "workspace/workspaceFolders" }));
      expect(s.messages().filter((m) => m.id === 9)).toEqual([{ jsonrpc: "2.0", id: 9, result: [{ uri: "file:///proj", name: "proj" }] }]);
    });

    it("leaves other messages naming the method to the client", async () => {
      conn.ensure();
      await initialize();
      const s = sockets[0]!;
      // A notification, not a request: nothing to answer.
      s.receive(JSON.stringify({ jsonrpc: "2.0", method: "window/workDoneProgress/create", params: {} }));
      // Another method that only mentions it.
      s.receive(JSON.stringify({ jsonrpc: "2.0", id: 8, method: "workspace/configuration", params: { items: [{ section: "window/workDoneProgress/create" }] } }));
      expect(s.messages().filter((m) => m.id === 8)).toEqual([{ jsonrpc: "2.0", id: 8, error: { code: -32601, message: "Method not implemented" } }]);
      s.receive(JSON.stringify({ jsonrpc: "2.0", id: 10, method: "workspace/configuration", params: { items: [{ section: "workspace/workspaceFolders" }] } }));
      expect(s.messages().filter((m) => m.id === 10)).toEqual([{ jsonrpc: "2.0", id: 10, error: { code: -32601, message: "Method not implemented" } }]);
    });

    it("follows the work the server reports, the latest first, until it ends", async () => {
      conn.ensure();
      await initialize();
      const s = sockets[0]!;
      expect(conn.progress).toBeNull();
      progress(s, "load", { kind: "begin", title: "Loading packages" });
      expect(conn.progress).toEqual({ title: "Loading packages", message: undefined, percentage: undefined });
      progress(s, "load", { kind: "report", message: "3/10", percentage: 30 });
      expect(conn.progress).toEqual({ title: "Loading packages", message: "3/10", percentage: 30 });
      progress(s, "load", { kind: "report" });
      expect(conn.progress).toEqual({ title: "Loading packages", message: "3/10", percentage: 30 });
      progress(s, 2, { kind: "begin", message: "go.mod", percentage: 0 });
      expect(conn.progress).toEqual({ title: "", message: "go.mod", percentage: 0 });
      progress(s, 2, { kind: "end" });
      expect(conn.progress).toMatchObject({ title: "Loading packages" });
      // A token it never began is ignored.
      const before = conn.version;
      progress(s, "other", { kind: "report", message: "x" });
      progress(s, "other", { kind: "end" });
      expect(conn.version).toBe(before);
      progress(s, "load", { kind: "end" });
      expect(conn.progress).toBeNull();
    });

    it("forgets the work once the server stops", async () => {
      conn.ensure();
      await initialize();
      progress(sockets[0]!, "load", { kind: "begin", title: "Loading packages" });
      sockets[0]!.end(4500);
      expect(conn.progress).toBeNull();
    });
  });

  it.each([
    ["no container", async () => ({ languages: {} })],
    ["status fails", async () => Promise.reject(new Error("down"))],
  ])("keeps no container when the status has none: %s", async (_name, status) => {
    fetchStatus.mockImplementation(status);
    conn.ensure();
    await initialize();
    expect(conn.state).toBe("ready");
    expect(conn.containerId).toBeNull();
  });

  it.each([
    [4404, "not_installed"],
    [4500, "exited"],
    [4501, "failed"],
    [1006, "closed"],
  ])("says why the socket closed with %d", async (code, state) => {
    conn.ensure();
    await initialize();
    sockets[0]!.end(code);
    expect(conn.state).toBe(state);
  });

  it.each([
    [4404, "not_installed"],
    [4500, "exited"],
  ])("says why the socket closed with %d before the server answered", async (code, state) => {
    conn.ensure();
    sockets[0]!.open();
    sockets[0]!.end(code);
    await flush();
    expect(conn.state).toBe(state);
    expect(conn.progress).toBeNull();
  });

  it("starts again after the socket closed, but a stopped server waits for restart", async () => {
    conn.ensure();
    sockets[0]!.end(1006);
    conn.ensure();
    expect(sockets).toHaveLength(2);
    sockets[1]!.end(4500);
    conn.ensure();
    expect(sockets).toHaveLength(2);
    conn.restart();
    expect(sockets).toHaveLength(3);
    await initialize();
    expect(conn.state).toBe("ready");
  });

  it("restarts a running server without counting it ready early", async () => {
    conn.ensure();
    await initialize();
    conn.restart();
    expect(sockets[0]!.closed).toBe(true);
    await flush();
    expect(conn.state).toBe("connecting");
    // The old socket closing later says nothing about the new server.
    sockets[0]!.end(1000);
    expect(conn.state).toBe("connecting");
    await initialize();
    expect(conn.state).toBe("ready");
  });

  it("fails when the server refuses to start", async () => {
    conn.ensure();
    await initialize(sockets[0]!, { error: { code: -32603, message: "boom" } });
    expect(conn.state).toBe("failed");
    expect(sockets[0]!.closed).toBe(true);
  });

  it("ignores a server that started just as its socket closed", async () => {
    // An open file's didOpen goes out as the server finishes starting, before
    // the connection hears it did; the socket closes then.
    const view = new EditorView({ doc: "package a\n", extensions: conn.client.plugin("file:///proj/a.go", "go") });
    conn.ensure();
    const s = sockets[0]!;
    const send = s.send.bind(s);
    s.send = (msg: string) => {
      send(msg);
      if (JSON.parse(msg).method === "textDocument/didOpen") s.end(1006);
    };
    await initialize(s);
    expect(s.messages().map((m) => m.method)).toContain("textDocument/didOpen");
    expect(seen).toEqual(["connecting", "closed"]);
    view.destroy();
  });

  it("shows the server's errors and warnings over the editor, not its info", async () => {
    const view = new EditorView({ doc: "package a\n", extensions: conn.client.plugin("file:///proj/a.go", "go") });
    conn.ensure();
    await initialize();
    const say = (type: number, message: string) => sockets[0]!.receive(JSON.stringify({ jsonrpc: "2.0", method: "window/showMessage", params: { type, message } }));
    say(3, "Finished loading packages.");
    say(4, "a log line");
    expect(view.dom.querySelector(".cm-lsp-message")).toBeNull();
    say(1, "gopls crashed");
    expect(view.dom.querySelector(".cm-lsp-message-error")?.textContent).toContain("gopls crashed");
    view.destroy();
  });

  it("waits for the socket however long the container takes, then gives the server its own time", async () => {
    vi.useFakeTimers();
    conn.ensure();
    await vi.advanceTimersByTimeAsync(REQUEST_TIMEOUT_MS * 10);
    expect(conn.state).toBe("connecting");
    expect(sockets[0]!.sent).toEqual([]);
    await initialize();
    expect(conn.state).toBe("ready");
  });

  it("starts no client on a replaced socket that opens late", async () => {
    conn.ensure();
    conn.restart();
    sockets[0]!.open();
    expect(sockets[0]!.sent).toEqual([]);
    await initialize();
    expect(conn.state).toBe("ready");
  });

  it("ignores a replaced server's start timing out", async () => {
    vi.useFakeTimers();
    conn.ensure();
    sockets[0]!.open();
    conn.restart();
    await initialize();
    expect(conn.state).toBe("ready");
    await vi.advanceTimersByTimeAsync(REQUEST_TIMEOUT_MS + 1);
    expect(conn.state).toBe("ready");
  });

  it.each([
    ["blood", true],
    ["go", false],
  ])("has the %s server re-read the project when it has no answer: %s", (language, rereads) => {
    const c = new LspConnection({ channelId: "ch-1", language, rootPath: "/proj" });
    expect(c.client instanceof RereadClient).toBe(rereads);
  });

  it("stops for good", async () => {
    conn.ensure();
    await initialize();
    conn.dispose();
    expect(sockets[0]!.closed).toBe(true);
    sockets[0]!.end(1000);
    expect(conn.state).toBe("ready");
    conn.dispose();
  });

  it("opens files the server points to through the last opener set", () => {
    const ws = conn.client.workspace as unknown as { display: (path: string) => boolean };
    expect(ws.display("/proj/a.go")).toBe(false);
    conn.setOpener((path) => path === "/proj/a.go");
    expect(ws.display("/proj/a.go")).toBe(true);
    expect(ws.display("/proj/b.go")).toBe(false);
  });

  it("starts the server on the channel's directories as its workspace folders", async () => {
    const s = new FakeSocket();
    const multi = new LspConnection({ channelId: "ch-1", language: "python", rootPath: "/proj", folders: ["/proj", "/home/u/.extra dir"], openSocket: () => asWebSocket(s), fetchStatus });
    expect(conn.folders).toEqual(["/proj"]);
    expect(multi.folders).toEqual(["/proj", "/home/u/.extra dir"]);
    multi.ensure();
    s.open();
    const init = s.messages().find((m) => m.method === "initialize")!;
    expect(init.params).toMatchObject({
      rootUri: "file:///proj",
      workspaceFolders: [
        { uri: "file:///proj", name: "proj" },
        { uri: "file:///home/u/.extra%20dir", name: ".extra dir" },
      ],
      capabilities: { workspace: { workspaceFolders: true } },
    });
    // Other messages go as the client wrote them.
    s.receive(JSON.stringify({ jsonrpc: "2.0", id: init.id, result: { capabilities: {} } }));
    await flush();
    expect(s.messages().find((m) => m.method === "initialized")).toEqual({ jsonrpc: "2.0", method: "initialized", params: {} });
    // basedpyright checks in pyright's standard mode, not its stricter own.
    expect(s.messages().filter((m) => m.method === "workspace/didChangeConfiguration")).toEqual([
      { jsonrpc: "2.0", method: "workspace/didChangeConfiguration", params: { settings: { basedpyright: { analysis: { typeCheckingMode: "standard" } } } } },
    ]);
    multi.client.notification("workspace/didChangeConfiguration", { settings: "initialize" });
    await flush();
    expect(s.messages().at(-1)).toEqual({ jsonrpc: "2.0", method: "workspace/didChangeConfiguration", params: { settings: "initialize" } });
    s.receive(JSON.stringify({ jsonrpc: "2.0", id: 3, method: "workspace/workspaceFolders" }));
    expect(s.messages().find((m) => m.id === 3)).toMatchObject({ result: [{ uri: "file:///proj" }, { uri: "file:///home/u/.extra%20dir" }] });
  });

  it("uses the daemon's socket and status by default", () => {
    const deps: LspConnectionDeps = { channelId: "ch-1", language: "go", rootPath: "/p" };
    expect(new LspConnection(deps).state).toBe("idle");
  });
});

describe("LspConnections", () => {
  const fake = (deps: LspConnectionDeps) => ({ ...deps, dispose: vi.fn() }) as unknown as LspConnection;

  it("shares a channel's connection per language and replaces it when the root moves", () => {
    const make = vi.fn(fake);
    const conns = new LspConnections(make);
    const go = conns.get("ch-1", "go", "/p");
    expect(conns.get("ch-1", "go", "/p")).toBe(go);
    expect(conns.get("ch-1", "python", "/p")).not.toBe(go);
    const moved = conns.get("ch-1", "go", "/q");
    expect(moved).not.toBe(go);
    expect(go.dispose).toHaveBeenCalled();
    expect(make).toHaveBeenCalledTimes(3);
    expect(conns.get("ch-1", "go", "/q", ["/q"])).toBe(moved);
    const wider = conns.get("ch-1", "go", "/q", ["/q", "/x"]);
    expect(wider).not.toBe(moved);
    expect(moved.dispose).toHaveBeenCalled();
    expect(conns.get("ch-1", "go", "/q", ["/q", "/x"])).toBe(wider);
  });

  it("stops a channel's servers once no editor holds it", () => {
    const conns = new LspConnections(fake);
    const go = conns.get("ch-1", "go", "/p");
    const other = conns.get("ch-2", "go", "/p");
    const a = conns.hold("ch-1");
    const b = conns.hold("ch-1");
    a();
    a();
    expect(go.dispose).not.toHaveBeenCalled();
    b();
    expect(go.dispose).toHaveBeenCalledTimes(1);
    expect(other.dispose).not.toHaveBeenCalled();
    expect(conns.get("ch-1", "go", "/p")).not.toBe(go);
  });

  it("keeps one connection per project until the channel's editors go", () => {
    const conns = new LspConnections(fake);
    const release = conns.hold("ch-1");
    const app = conns.getForProject("ch-1", "blood", "/p/app");
    const lib = conns.getForProject("ch-1", "blood", "/p/lib");
    expect(app.rootPath).toBe("/p/app");
    expect(lib).not.toBe(app);
    expect(conns.getForProject("ch-1", "blood", "/p/app")).toBe(app);
    expect(app.dispose).not.toHaveBeenCalled();
    release();
    expect(app.dispose).toHaveBeenCalledTimes(1);
    expect(lib.dispose).toHaveBeenCalledTimes(1);
  });

  it("makes real connections by default", () => {
    expect(new LspConnections().get("ch-1", "go", "/p")).toBeInstanceOf(LspConnection);
  });
});
