import { sendMessage } from "../../api/channels";
import { getChatInput, getWorkspace } from "../../uiBridge/registry";
import type { ChatPaneInput } from "../../uiBridge/types";
import { draftText } from "../chat/chatDrafts";

/** How much of the code an ask quotes. */
export const MAX_ASK_CHARS = 4000;

/** A fence for text: longer than any run of backticks in it. */
function fence(text: string): string {
  const longest = Math.max(0, ...[...text.matchAll(/`+/g)].map((m) => m[0].length));
  return "`".repeat(Math.max(3, longest + 1));
}

/**
 * askMessage is the chat message that asks the agent about lines start..end
 * of path: "Explain path:start-end", with what they're about (a walkthrough
 * step's title) when given, then their text in a fenced block, cut to
 * MAX_ASK_CHARS.
 */
export function askMessage(path: string, start: number, end: number, text: string, about?: string): string {
  const lines = start === end ? `${start}` : `${start}-${end}`;
  const cut = text.length > MAX_ASK_CHARS;
  const code = cut ? text.slice(0, MAX_ASK_CHARS) : text;
  const f = fence(code);
  return [`Explain ${path}:${lines}${about ? ` (${about})` : ""}`, "", `${f}\n${code.replace(/\n$/, "")}\n${f}`, ...(cut ? ["", `(The first ${MAX_ASK_CHARS} characters of the lines.)`] : [])].join(
    "\n",
  );
}

/**
 * quoteMessage quotes lines start..end of path for the chat composer, as a
 * markdown blockquote of "path:start-end" over their text in a fenced block,
 * cut to MAX_ASK_CHARS, ending on a blank line for the user's question.
 */
export function quoteMessage(path: string, start: number, end: number, text: string): string {
  const lines = start === end ? `${start}` : `${start}-${end}`;
  const cut = text.length > MAX_ASK_CHARS;
  const code = cut ? text.slice(0, MAX_ASK_CHARS) : text;
  const f = fence(code);
  const body = [`${path}:${lines}`, f, ...code.replace(/\n$/, "").split("\n"), f, ...(cut ? [`(The first ${MAX_ASK_CHARS} characters of the lines.)`] : [])];
  // The blank line after closes the quote and leaves the caret under it.
  return `${body.map((l) => (l ? `> ${l}` : ">")).join("\n")}\n\n`;
}

export interface AskDeps {
  /** The chat pane of the channel's workspace, if it shows one. */
  chat(channelId: string): ChatPaneInput | undefined;
  send(channelId: string, text: string): Promise<void>;
}

const appDeps: AskDeps = {
  chat: (channelId) => {
    const pane = getWorkspace(channelId)
      ?.view()
      .panes.find((p) => p.panel === "chat");
    return pane ? getChatInput(channelId, pane.id) : undefined;
  },
  send: (channelId, text) => sendMessage(channelId, text),
};

/** askAgent queues message in the channel's chat: as its chat pane's
 *  composer sends it (in the chat's mode) when the workspace shows one. */
export async function askAgent(channelId: string, message: string, deps: AskDeps = appDeps): Promise<void> {
  const chat = deps.chat(channelId);
  if (chat) await chat.send(message);
  else await deps.send(channelId, message);
}

export interface QuoteDeps {
  /** The chat pane of the channel's workspace, if it shows one. */
  chat(channelId: string): ChatPaneInput | undefined;
  /** Opens (or shows) the channel's chat pane. */
  openChat(channelId: string): void;
  /** Adds text to the mounted chat composer of the channel. */
  compose(channelId: string, text: string): void;
  draft: { get(channelId: string): string | undefined; set(channelId: string, text: string): void };
}

const appQuoteDeps: QuoteDeps = {
  chat: appDeps.chat,
  openChat: (channelId) => window.dispatchEvent(new CustomEvent("loop:open-panel", { detail: { channelId, panel: "chat", anchorPanel: "editor" } })),
  compose: (channelId, text) => window.dispatchEvent(new CustomEvent("loop:chat-compose", { detail: { channelId, text } })),
  draft: draftText,
};

/** quoteInChat puts text in the channel's chat composer without sending it,
 *  for the user to ask their question under: in the shown composer, or in
 *  the draft the chat pane it opens starts from. */
export function quoteInChat(channelId: string, text: string, deps: QuoteDeps = appQuoteDeps): void {
  const shown = deps.chat(channelId);
  if (!shown) {
    const prev = deps.draft.get(channelId) ?? "";
    deps.draft.set(channelId, prev.trim() ? `${prev.replace(/\n+$/, "")}\n\n${text}` : text);
  }
  deps.openChat(channelId);
  if (shown) deps.compose(channelId, text);
}
