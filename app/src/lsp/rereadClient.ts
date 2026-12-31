import { LSPClient } from "@codemirror/lsp-client";

/** How long after a re-read a hover without an answer asks for the next. */
export const HOVER_REREAD_MS = 10000;

const DEFINITION = "textDocument/definition";
const HOVER = "textDocument/hover";

/**
 * A client for a server that reads the project's files again only when a
 * file is saved. One started while any of them didn't parse answers nothing
 * about every file, even once it's fixed, and one running has no answer for
 * a symbol whose file changed on disk. So a definition or hover without an
 * answer is asked for again after a save notice, which leaves the text of
 * the open files as the editor has it.
 *
 * Reading a project takes the server a second or so, and most hovers
 * without an answer are over nothing at all: those ask for it only now and
 * then.
 */
export class RereadClient extends LSPClient {
  private rereadAt = Number.NEGATIVE_INFINITY;

  async request<Params, Result>(method: string, params: Params): Promise<Result> {
    const result = await super.request<Params, Result>(method, params);
    if (result !== null || !this.rereads(method)) return result;
    this.rereadAt = performance.now();
    const { textDocument } = params as { textDocument: { uri: string } };
    this.notification("textDocument/didSave", { textDocument: { uri: textDocument.uri } });
    return super.request<Params, Result>(method, params);
  }

  private rereads(method: string): boolean {
    return method === DEFINITION || (method === HOVER && performance.now() - this.rereadAt >= HOVER_REREAD_MS);
  }
}
