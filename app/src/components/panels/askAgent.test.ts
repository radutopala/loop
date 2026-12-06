// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { sendMessage } from "../../api/channels";
import { registerChatInput, registerWorkspace } from "../../uiBridge/registry";
import type { ChatPaneInput, WorkspaceController } from "../../uiBridge/types";
import { draftText } from "../chat/chatDrafts";
import { type AskDeps, askAgent, askMessage, MAX_ASK_CHARS, type QuoteDeps, quoteInChat, quoteMessage } from "./askAgent";

vi.mock("../../api/channels", () => ({ sendMessage: vi.fn(async () => {}) }));

describe("askMessage", () => {
  it("asks about the lines, quoting them", () => {
    expect(askMessage("/root/main.go", 3, 5, "func a() {\n\treturn\n}\n")).toBe("Explain /root/main.go:3-5\n\n```\nfunc a() {\n\treturn\n}\n```");
  });

  it("names one line, and what it's about", () => {
    expect(askMessage("main.go", 7, 7, "x := 1", "The counter")).toBe("Explain main.go:7 (The counter)\n\n```\nx := 1\n```");
  });

  it("fences text with backticks in it", () => {
    expect(askMessage("a.md", 1, 1, "````go")).toBe("Explain a.md:1\n\n`````\n````go\n`````");
  });

  it("cuts long text short, saying so", () => {
    const msg = askMessage("a.go", 1, 900, "y".repeat(MAX_ASK_CHARS + 5));
    expect(msg).toContain(`\`\`\`\n${"y".repeat(MAX_ASK_CHARS)}\n\`\`\``);
    expect(msg.endsWith(`(The first ${MAX_ASK_CHARS} characters of the lines.)`)).toBe(true);
  });
});

class FakeDeps implements AskDeps {
  sent: string[] = [];
  chatSent: string[] = [];
  hasChat = true;
  chat(channelId: string): ChatPaneInput | undefined {
    if (!this.hasChat) return undefined;
    return {
      busy: () => false,
      blocked: () => null,
      messages: () => [],
      send: async (text) => {
        this.chatSent.push(`${channelId} ${text}`);
      },
    };
  }
  async send(channelId: string, text: string) {
    this.sent.push(`${channelId} ${text}`);
  }
}

describe("askAgent", () => {
  it("queues the message as the chat pane's composer does", async () => {
    const deps = new FakeDeps();
    await askAgent("c1", "Explain a.go:1", deps);
    expect(deps.chatSent).toEqual(["c1 Explain a.go:1"]);
    expect(deps.sent).toEqual([]);
  });

  it("sends it to the channel without a chat pane", async () => {
    const deps = new FakeDeps();
    deps.hasChat = false;
    await askAgent("c1", "Explain a.go:1", deps);
    expect(deps.sent).toEqual(["c1 Explain a.go:1"]);
  });
});

describe("askAgent with the app's deps", () => {
  const unregister: (() => void)[] = [];
  afterEach(() => {
    for (const u of unregister.splice(0)) u();
    vi.mocked(sendMessage).mockClear();
  });

  // workspace registers a workspace for channelId whose view shows panes.
  function workspace(channelId: string, panes: { id: string; panel: string }[]) {
    const view = () => ({ tab: "main", tabs: ["main"], canvas: false, panes });
    unregister.push(registerWorkspace(channelId, { view } as unknown as WorkspaceController));
  }

  it("sends through the workspace's chat pane composer", async () => {
    const chatSent: string[] = [];
    workspace("c1", [
      { id: "p1", panel: "editor" },
      { id: "p2", panel: "chat" },
    ]);
    unregister.push(
      registerChatInput("c1", "p2", {
        busy: () => false,
        blocked: () => null,
        messages: () => [],
        send: async (text) => {
          chatSent.push(text);
        },
      }),
    );
    await askAgent("c1", "Explain a.go:1");
    expect(chatSent).toEqual(["Explain a.go:1"]);
    expect(sendMessage).not.toHaveBeenCalled();
  });

  it("sends to the channel when the workspace shows no chat pane", async () => {
    workspace("c2", [{ id: "p1", panel: "editor" }]);
    await askAgent("c2", "Explain b.go:2");
    expect(sendMessage).toHaveBeenCalledWith("c2", "Explain b.go:2");
  });

  it("sends to the channel without a workspace", async () => {
    await askAgent("c3", "Explain c.go:3");
    expect(sendMessage).toHaveBeenCalledWith("c3", "Explain c.go:3");
  });
});

describe("quoteMessage", () => {
  it("quotes the lines under their place, leaving a line for the question", () => {
    expect(quoteMessage("/root/main.go", 3, 5, "func a() {\n\n}\n")).toBe("> /root/main.go:3-5\n> ```\n> func a() {\n>\n> }\n> ```\n\n");
  });

  it("names one line and fences text with backticks in it", () => {
    expect(quoteMessage("a.md", 1, 1, "```")).toBe("> a.md:1\n> ````\n> ```\n> ````\n\n");
  });

  it("cuts long text short, saying so", () => {
    const msg = quoteMessage("a.go", 1, 900, "y".repeat(MAX_ASK_CHARS + 5));
    expect(msg).toContain(`> ${"y".repeat(MAX_ASK_CHARS)}\n> \`\`\`\n> (The first ${MAX_ASK_CHARS} characters of the lines.)\n\n`);
  });
});

class FakeQuoteDeps implements QuoteDeps {
  hasChat = true;
  calls: string[] = [];
  drafts = new Map<string, string>();
  chat(channelId: string): ChatPaneInput | undefined {
    return this.hasChat ? new FakeDeps().chat(channelId) : undefined;
  }
  openChat(channelId: string) {
    this.calls.push(`open ${channelId}`);
  }
  compose(channelId: string, text: string) {
    this.calls.push(`compose ${channelId} ${text}`);
  }
  draft = {
    get: (channelId: string) => this.drafts.get(channelId),
    set: (channelId: string, text: string) => void this.drafts.set(channelId, text),
  };
}

describe("quoteInChat", () => {
  it("adds the quote to the shown composer", () => {
    const deps = new FakeQuoteDeps();
    quoteInChat("c1", "> q\n\n", deps);
    expect(deps.calls).toEqual(["open c1", "compose c1 > q\n\n"]);
    expect(deps.drafts.size).toBe(0);
  });

  it.each([
    ["starts the draft", undefined, "> q\n\n"],
    ["starts a blank draft", " \n", "> q\n\n"],
    ["adds to the draft", "hi\n", "hi\n\n> q\n\n"],
  ])("%s of a chat pane it opens", (_name, prev, want) => {
    const deps = new FakeQuoteDeps();
    deps.hasChat = false;
    if (prev !== undefined) deps.drafts.set("c1", prev);
    quoteInChat("c1", "> q\n\n", deps);
    expect(deps.drafts.get("c1")).toBe(want);
    expect(deps.calls).toEqual(["open c1"]);
  });

  it("opens the chat by the editor and composes in it with the app's deps", () => {
    const events: [string, unknown][] = [];
    const record = (e: Event) => events.push([e.type, (e as CustomEvent).detail]);
    window.addEventListener("loop:open-panel", record);
    window.addEventListener("loop:chat-compose", record);
    const unregister = [
      registerWorkspace("q1", { view: () => ({ tab: "main", tabs: ["main"], canvas: false, panes: [{ id: "p2", panel: "chat" }] }) } as unknown as WorkspaceController),
      registerChatInput("q1", "p2", new FakeDeps().chat("q1") as ChatPaneInput),
    ];
    try {
      quoteInChat("q1", "> q\n\n");
      quoteInChat("q2", "> r\n\n");
      expect(events).toEqual([
        ["loop:open-panel", { channelId: "q1", panel: "chat", anchorPanel: "editor" }],
        ["loop:chat-compose", { channelId: "q1", text: "> q\n\n" }],
        ["loop:open-panel", { channelId: "q2", panel: "chat", anchorPanel: "editor" }],
      ]);
      expect(draftText.get("q2")).toBe("> r\n\n");
    } finally {
      for (const u of unregister) u();
      draftText.delete("q2");
      window.removeEventListener("loop:open-panel", record);
      window.removeEventListener("loop:chat-compose", record);
    }
  });
});
