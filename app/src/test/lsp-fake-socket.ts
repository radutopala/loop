// A WebSocket stand-in the tests drive: they open and close it, and read
// and answer what was sent.
export class FakeSocket {
  readyState = 0;
  sent: string[] = [];
  closed = false;
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: unknown }) => void) | null = null;
  onclose: ((e: { code: number; reason: string }) => void) | null = null;

  send(msg: string) {
    this.sent.push(msg);
  }
  close() {
    this.closed = true;
  }
  open() {
    this.readyState = 1;
    this.onopen?.();
  }
  receive(data: unknown) {
    this.onmessage?.({ data });
  }
  end(code: number, reason = "") {
    this.readyState = 3;
    this.onclose?.({ code, reason });
  }
  /** The JSON-RPC messages sent, parsed. */
  messages(): Array<{ id?: number; method?: string; params?: unknown }> {
    return this.sent.map((m) => JSON.parse(m));
  }
}

export function asWebSocket(s: FakeSocket): WebSocket {
  return s as unknown as WebSocket;
}
