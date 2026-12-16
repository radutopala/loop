import type { Transport } from "@codemirror/lsp-client";

/** A Transport over a WebSocket carrying one JSON-RPC message per text
 *  frame. Messages sent before the socket opens wait for it; ones sent
 *  after it closes are dropped. */
export interface SocketTransport extends Transport {
  /** Closes the socket. */
  close(): void;
}

// WebSocket ready states.
const CONNECTING = 0;
const OPEN = 1;

export interface SocketTransportOptions {
  /** Called once the socket opens. */
  onOpen?: () => void;
  onClose: (code: number, reason: string) => void;
  /** Sees each message first; one it returns true for goes no further. */
  intercept?: (message: string) => boolean;
  /** Sees each message sent first; what it returns is sent instead. */
  rewrite?: (message: string) => string;
}

export function socketTransport(ws: WebSocket, { onOpen, onClose, intercept, rewrite }: SocketTransportOptions): SocketTransport {
  const handlers = new Set<(value: string) => void>();
  let queued: string[] = [];
  ws.onopen = () => {
    for (const msg of queued) ws.send(msg);
    queued = [];
    onOpen?.();
  };
  ws.onmessage = (event: MessageEvent) => {
    if (typeof event.data !== "string") return;
    if (intercept?.(event.data)) return;
    for (const h of handlers) h(event.data);
  };
  ws.onclose = (event: CloseEvent) => {
    queued = [];
    onClose(event.code, event.reason);
  };
  return {
    send(message) {
      if (rewrite) message = rewrite(message);
      if (ws.readyState === CONNECTING) queued.push(message);
      else if (ws.readyState === OPEN) ws.send(message);
    },
    subscribe(handler) {
      handlers.add(handler);
    },
    unsubscribe(handler) {
      handlers.delete(handler);
    },
    close() {
      ws.close();
    },
  };
}
