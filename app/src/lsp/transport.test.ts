import { describe, expect, it, vi } from "vitest";
import { asWebSocket, FakeSocket } from "../test/lsp-fake-socket";
import { socketTransport } from "./transport";

describe("socketTransport", () => {
  it("holds messages until the socket opens and drops them once closed", () => {
    const ws = new FakeSocket();
    const onClose = vi.fn();
    const t = socketTransport(asWebSocket(ws), { onClose });
    t.send("a");
    t.send("b");
    expect(ws.sent).toEqual([]);
    ws.open();
    expect(ws.sent).toEqual(["a", "b"]);
    t.send("c");
    expect(ws.sent).toEqual(["a", "b", "c"]);

    ws.end(4404, "not_installed");
    expect(onClose).toHaveBeenCalledWith(4404, "not_installed");
    t.send("d");
    expect(ws.sent).toEqual(["a", "b", "c"]);
    t.close();
    expect(ws.closed).toBe(true);
  });

  it("says when the socket opens, after sending what waited", () => {
    const ws = new FakeSocket();
    const t = socketTransport(asWebSocket(ws), { onOpen: () => expect(ws.sent).toEqual(["a"]), onClose: () => {} });
    t.send("a");
    ws.open();
    expect.assertions(1);
  });

  it("drops what was waiting when the socket never opens", () => {
    const ws = new FakeSocket();
    const t = socketTransport(asWebSocket(ws), { onClose: () => {} });
    t.send("a");
    ws.end(1006);
    ws.open();
    expect(ws.sent).toEqual([]);
  });

  it("hands text frames to its subscribers", () => {
    const ws = new FakeSocket();
    const t = socketTransport(asWebSocket(ws), { onClose: () => {} });
    const h = vi.fn();
    t.subscribe(h);
    ws.receive("{}");
    ws.receive(new ArrayBuffer(2));
    expect(h).toHaveBeenCalledExactlyOnceWith("{}");
    t.unsubscribe(h);
    ws.receive("{}");
    expect(h).toHaveBeenCalledTimes(1);
  });

  it("sends what rewrite makes of each message", () => {
    const ws = new FakeSocket();
    const t = socketTransport(asWebSocket(ws), { onClose: () => {}, rewrite: (msg) => msg.toUpperCase() });
    t.send("a");
    ws.open();
    t.send("b");
    expect(ws.sent).toEqual(["A", "B"]);
  });

  it("lets intercept keep a message from its subscribers", () => {
    const ws = new FakeSocket();
    const t = socketTransport(asWebSocket(ws), { onClose: () => {}, intercept: (msg) => msg === "mine" });
    const h = vi.fn();
    t.subscribe(h);
    ws.receive("mine");
    ws.receive("theirs");
    expect(h).toHaveBeenCalledExactlyOnceWith("theirs");
  });
});
