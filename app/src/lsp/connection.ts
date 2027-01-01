import { hoverTooltips, LSPClient, serverCompletion, serverDiagnostics, signatureHelp } from "@codemirror/lsp-client";
import { fetchLspStatus, openLspSocket } from "../api/lsp";
import { RereadClient } from "./rereadClient";
import { type SocketTransport, socketTransport } from "./transport";
import { pathToUri } from "./uri";
import { EditorWorkspace } from "./workspace";

/** Where a language server connection is:
 *  - idle: not started; it starts as an editor first shows a file for it.
 *  - connecting: the server is starting.
 *  - ready: it answers.
 *  - not_installed: the channel's image doesn't have it.
 *  - exited, failed: it stopped; restart() starts it again.
 *  - closed: the socket went away (a daemon restart); the next file shown
 *    starts it again. */
export type LspConnectionState = "idle" | "connecting" | "ready" | "not_installed" | "exited" | "failed" | "closed";

/** Close codes the daemon ends the socket with. */
const CLOSE_STATES: Record<number, LspConnectionState> = { 4404: "not_installed", 4500: "exited", 4501: "failed" };

/** window/showMessage's MessageType for info; log is past it. */
const INFO_MESSAGE = 3;

/** Servers that report a file's diagnostics only when asked
 *  (textDocument/diagnostic), not by publishing them. */
const PULLS_DIAGNOSTICS = new Set(["typescript"]);

/** Servers that miss changes to the project's files on disk until a file is
 *  saved. */
const REREADS_ON_SAVE = new Set(["blood"]);

/** Settings a server gets once it's up (workspace/didChangeConfiguration;
 *  the client doesn't answer workspace/configuration). basedpyright's own
 *  default mode warns wherever a type is Any or unknown, such as anything
 *  json.load returns: standard is pyright's default. A project's
 *  pyrightconfig.json or pyproject.toml still wins over it. */
const SERVER_SETTINGS: Record<string, unknown> = {
  python: { basedpyright: { analysis: { typeCheckingMode: "standard" } } },
};

/** Work a server reports doing ($/progress), such as loading packages. */
export interface LspProgress {
  title: string;
  message?: string;
  percentage?: number;
}

interface ProgressValue {
  kind: "begin" | "report" | "end";
  title?: string;
  message?: string;
  percentage?: number;
}

const PROGRESS_CREATE = "window/workDoneProgress/create";
const WORKSPACE_FOLDERS = "workspace/workspaceFolders";

/** How long a request (the first: the server starting) may take. */
export const REQUEST_TIMEOUT_MS = 20000;

export interface LspConnectionDeps {
  channelId: string;
  language: string;
  /** The server's workspace root: the channel's directory, or a project's. */
  rootPath: string;
  /** The server's workspace folders, rootPath first: the channel's
   *  directory and its extra ones. Just rootPath when left out. */
  folders?: string[];
  openSocket?: (channelId: string, language: string) => WebSocket;
  fetchStatus?: typeof fetchLspStatus;
}

/** A channel's language server for one language, shared by its editors. */
export class LspConnection {
  readonly client: LSPClient;
  state: LspConnectionState = "idle";
  /** The shell container the server runs in, once it's up. */
  containerId: string | null = null;
  /** Counts changes to state, containerId and progress, for useSyncExternalStore. */
  version = 0;
  private transport: SocketTransport | null = null;
  private work = new Map<string | number, LspProgress>();
  private listeners = new Set<() => void>();
  private opener: ((path: string) => boolean) | null = null;
  private openSocket: (channelId: string, language: string) => WebSocket;
  private fetchStatus: typeof fetchLspStatus;

  constructor(private deps: LspConnectionDeps) {
    this.openSocket = deps.openSocket ?? openLspSocket;
    this.fetchStatus = deps.fetchStatus ?? fetchLspStatus;
    const Client = REREADS_ON_SAVE.has(deps.language) ? RereadClient : LSPClient;
    this.client = new Client({
      rootUri: pathToUri(deps.rootPath),
      timeout: REQUEST_TIMEOUT_MS,
      workspace: (client) => new EditorWorkspace(client, (path) => this.opener?.(path) ?? false),
      // workDoneProgress: servers report their work, which the editor shows
      // while it runs.
      // workspaceFolders: servers take the channel's extra directories as
      // folders of their workspace, as they do its own.
      extensions: [serverCompletion(), hoverTooltips(), signatureHelp(), serverDiagnostics(), { clientCapabilities: { window: { workDoneProgress: true }, workspace: { workspaceFolders: true } } }],
      notificationHandlers: {
        // Only errors and warnings show over the editor: info, such as
        // gopls's "Finished loading packages.", is noise there.
        "window/showMessage": (_client, params: { type: number }) => params.type >= INFO_MESSAGE,
        "$/progress": (_client, params: { token: string | number; value: ProgressValue }) => {
          this.onProgress(params.token, params.value);
          return true;
        },
      },
    });
  }

  get language(): string {
    return this.deps.language;
  }

  get rootPath(): string {
    return this.deps.rootPath;
  }

  get folders(): string[] {
    return this.deps.folders ?? [this.deps.rootPath];
  }

  /** The server's latest work still running, if any. */
  get progress(): LspProgress | null {
    let last: LspProgress | null = null;
    for (const p of this.work.values()) last = p;
    return last;
  }

  /** Whether the editor asks the server for diagnostics. */
  get pullsDiagnostics(): boolean {
    return PULLS_DIAGNOSTICS.has(this.deps.language);
  }

  /** Sets what opens a file the server points to in an editor tab, saying
   *  whether it could; the last editor to set it gets the files. */
  setOpener(opener: ((path: string) => boolean) | null): void {
    this.opener = opener;
  }

  /** Starts the server unless it runs, is starting, isn't installed or
   *  stopped: those wait for restart(). */
  ensure(): void {
    if (this.state === "idle" || this.state === "closed") this.connect();
  }

  /** Starts the server again. */
  restart(): void {
    this.transport?.close();
    this.connect();
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  /** Stops the server, for good. */
  dispose(): void {
    const t = this.transport;
    this.transport = null;
    t?.close();
    this.client.disconnect();
    this.listeners.clear();
  }

  private setState(state: LspConnectionState) {
    this.state = state;
    if (state !== "ready") this.work.clear();
    this.changed();
  }

  private changed() {
    this.version++;
    for (const l of this.listeners) l();
  }

  private onProgress(token: string | number, value: ProgressValue) {
    if (value.kind === "begin") {
      this.work.set(token, { title: value.title ?? "", message: value.message, percentage: value.percentage });
    } else {
      const p = this.work.get(token);
      if (!p) return;
      if (value.kind === "end") this.work.delete(token);
      else this.work.set(token, { title: p.title, message: value.message ?? p.message, percentage: value.percentage ?? p.percentage });
    }
    this.changed();
  }

  private connect() {
    const ws = this.openSocket(this.deps.channelId, this.deps.language);
    const transport: SocketTransport = socketTransport(ws, {
      // The daemon opens the socket once the shell container runs, which
      // can take minutes while its image builds: the client starts then,
      // so the server's start alone counts against the request timeout.
      onOpen: () => {
        if (this.transport === transport) this.initialize(transport);
      },
      onClose: (code) => {
        if (this.transport !== transport) return;
        this.transport = null;
        this.client.disconnect();
        this.setState(CLOSE_STATES[code] ?? "closed");
      },
      // The client refuses requests from the server, and a server whose
      // progress token is refused reports nothing: those requests, and the
      // workspace folders asked for, are answered here.
      intercept: (msg) => {
        if (!msg.includes(PROGRESS_CREATE) && !msg.includes(WORKSPACE_FOLDERS)) return false;
        const req = JSON.parse(msg) as { id?: string | number; method?: string };
        if (req.id === undefined) return false;
        let result: unknown;
        if (req.method === PROGRESS_CREATE) result = null;
        else if (req.method === WORKSPACE_FOLDERS) result = this.workspaceFolders();
        else return false;
        transport.send(JSON.stringify({ jsonrpc: "2.0", id: req.id, result }));
        return true;
      },
      // The client's initialize names only the root: the folders go in it.
      rewrite: (msg) => {
        if (!msg.includes('"initialize"')) return msg;
        const req = JSON.parse(msg) as { method?: string; params: Record<string, unknown> };
        if (req.method !== "initialize") return msg;
        req.params.workspaceFolders = this.workspaceFolders();
        return JSON.stringify(req);
      },
    });
    this.transport = transport;
    this.setState("connecting");
    // A fresh initializing promise: the client keeps the resolved one of a
    // server it was never disconnected from.
    this.client.disconnect();
  }

  /** The server's workspace folders, as LSP's WorkspaceFolder. */
  private workspaceFolders(): Array<{ uri: string; name: string }> {
    return this.folders.map((p) => ({ uri: pathToUri(p), name: p.slice(p.lastIndexOf("/") + 1) }));
  }

  private initialize(transport: SocketTransport) {
    this.client.connect(transport);
    this.client.initializing.then(
      () => {
        if (this.transport !== transport) return;
        const settings = SERVER_SETTINGS[this.deps.language];
        if (settings) this.client.notification("workspace/didChangeConfiguration", { settings });
        this.setState("ready");
        this.fetchStatus(this.deps.channelId).then(
          (st) => {
            this.containerId = st.container_id ?? null;
            this.changed();
          },
          () => {},
        );
      },
      () => {
        if (this.transport !== transport) return;
        this.transport = null;
        transport.close();
        this.client.disconnect();
        this.setState("failed");
      },
    );
  }
}

/** The language server connections, one per channel and language, or per
 *  project for a language whose server takes one project. */
export class LspConnections {
  private conns = new Map<string, LspConnection>();
  private holds = new Map<string, number>();

  constructor(private make: (deps: LspConnectionDeps) => LspConnection = (deps) => new LspConnection(deps)) {}

  /** The channel's connection for language, rooted at rootPath with the
   *  workspace folders given; a root or folders that changed get a new one. */
  get(channelId: string, language: string, rootPath: string, folders: string[] = [rootPath]): LspConnection {
    const key = `${channelId}\n${language}`;
    const existing = this.conns.get(key);
    if (existing && existing.rootPath === rootPath && existing.folders.join("\n") === folders.join("\n")) return existing;
    existing?.dispose();
    const conn = this.make({ channelId, language, rootPath, folders });
    this.conns.set(key, conn);
    return conn;
  }

  /** The channel's connection for language rooted at a project's directory:
   *  each project has its own, so editors showing two don't stop each
   *  other's. */
  getForProject(channelId: string, language: string, project: string): LspConnection {
    const key = `${channelId}\n${language}\n${project}`;
    const existing = this.conns.get(key);
    if (existing) return existing;
    const conn = this.make({ channelId, language, rootPath: project });
    this.conns.set(key, conn);
    return conn;
  }

  /** Keeps the channel's servers while an editor shows its files; the
   *  returned release stops them once no editor does. */
  hold(channelId: string): () => void {
    this.holds.set(channelId, (this.holds.get(channelId) ?? 0) + 1);
    let held = true;
    return () => {
      if (!held) return;
      held = false;
      const n = this.holds.get(channelId)! - 1;
      if (n > 0) {
        this.holds.set(channelId, n);
        return;
      }
      this.holds.delete(channelId);
      this.release(channelId);
    };
  }

  private release(channelId: string): void {
    for (const [key, conn] of this.conns) {
      if (!key.startsWith(`${channelId}\n`)) continue;
      conn.dispose();
      this.conns.delete(key);
    }
  }
}

export const lspConnections = new LspConnections();
