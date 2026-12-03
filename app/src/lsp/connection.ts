import { hoverTooltips, LSPClient, serverCompletion, serverDiagnostics, signatureHelp } from "@codemirror/lsp-client";
import { fetchLspStatus, openLspSocket } from "../api/lsp";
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

/** How long a request (the first: the server starting) may take. */
export const REQUEST_TIMEOUT_MS = 20000;

export interface LspConnectionDeps {
  channelId: string;
  language: string;
  /** The channel's directory: the server's workspace root. */
  rootPath: string;
  openSocket?: (channelId: string, language: string) => WebSocket;
  fetchStatus?: typeof fetchLspStatus;
}

/** A channel's language server for one language, shared by its editors. */
export class LspConnection {
  readonly client: LSPClient;
  state: LspConnectionState = "idle";
  /** The shell container the server runs in, once it's up. */
  containerId: string | null = null;
  /** Counts changes to state and containerId, for useSyncExternalStore. */
  version = 0;
  private transport: SocketTransport | null = null;
  private listeners = new Set<() => void>();
  private opener: ((path: string) => boolean) | null = null;
  private openSocket: (channelId: string, language: string) => WebSocket;
  private fetchStatus: typeof fetchLspStatus;

  constructor(private deps: LspConnectionDeps) {
    this.openSocket = deps.openSocket ?? openLspSocket;
    this.fetchStatus = deps.fetchStatus ?? fetchLspStatus;
    this.client = new LSPClient({
      rootUri: pathToUri(deps.rootPath),
      timeout: REQUEST_TIMEOUT_MS,
      workspace: (client) => new EditorWorkspace(client, (path) => this.opener?.(path) ?? false),
      extensions: [serverCompletion(), hoverTooltips(), signatureHelp(), serverDiagnostics()],
      // Only errors and warnings show over the editor: info, such as
      // gopls's "Finished loading packages.", is noise there.
      notificationHandlers: { "window/showMessage": (_client, params: { type: number }) => params.type >= INFO_MESSAGE },
    });
  }

  get language(): string {
    return this.deps.language;
  }

  get rootPath(): string {
    return this.deps.rootPath;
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
    this.changed();
  }

  private changed() {
    this.version++;
    for (const l of this.listeners) l();
  }

  private connect() {
    const ws = this.openSocket(this.deps.channelId, this.deps.language);
    const transport: SocketTransport = socketTransport(ws, (code) => {
      if (this.transport !== transport) return;
      this.transport = null;
      this.client.disconnect();
      this.setState(CLOSE_STATES[code] ?? "closed");
    });
    this.transport = transport;
    this.setState("connecting");
    // A fresh initializing promise: the client keeps the resolved one of a
    // server it was never disconnected from.
    this.client.disconnect();
    this.client.connect(transport);
    this.client.initializing.then(
      () => {
        if (this.transport !== transport) return;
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

/** The language server connections, one per channel and language. */
export class LspConnections {
  private conns = new Map<string, LspConnection>();
  private holds = new Map<string, number>();

  constructor(private make: (deps: LspConnectionDeps) => LspConnection = (deps) => new LspConnection(deps)) {}

  /** The channel's connection for language, rooted at rootPath; a root that
   *  moved gets a new one. */
  get(channelId: string, language: string, rootPath: string): LspConnection {
    const key = `${channelId}\n${language}`;
    const existing = this.conns.get(key);
    if (existing && existing.rootPath === rootPath) return existing;
    existing?.dispose();
    const conn = this.make({ channelId, language, rootPath });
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
