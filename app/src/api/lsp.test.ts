import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { API, type FetchMock, fail, json, sent, stubFetch } from "../test/hooks-c-api-fetch";
import { fetchLspStatus, openLspSocket } from "./lsp";

let fetchMock: FetchMock;

beforeEach(() => {
  fetchMock = stubFetch();
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("lsp api", () => {
  it("fetches the status", async () => {
    fetchMock.mockResolvedValue(json({ languages: { go: "available" }, container_id: "sh1" }));
    await expect(fetchLspStatus("ch1")).resolves.toEqual({ languages: { go: "available" }, container_id: "sh1" });
    expect(sent(fetchMock).url).toBe(`${API}/api/channels/ch1/lsp/status`);
  });

  it("throws when the status fails", async () => {
    fetchMock.mockResolvedValue(fail(501, "Not Implemented"));
    await expect(fetchLspStatus("ch1")).rejects.toThrow("Failed to fetch language server status: Not Implemented");
  });

  it("opens the socket with the auth subprotocols", () => {
    const made: Array<{ url: string; protocols: string[] }> = [];
    vi.stubGlobal(
      "WebSocket",
      class {
        constructor(url: string, protocols: string[]) {
          made.push({ url, protocols });
        }
      },
    );
    openLspSocket("ch1", "go");
    expect(made).toEqual([{ url: "ws://localhost:8222/api/channels/ch1/lsp?language=go", protocols: ["loop"] }]);
  });
});
