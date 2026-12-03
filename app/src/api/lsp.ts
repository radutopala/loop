import { apiFetch, getApiUrl, getWsUrl, wsProtocols } from "./api";

/** A language server's state for a channel: "available" or "not_installed"
 *  in its shell container, "disabled" by its config, or "unknown" while no
 *  shell container runs to look in. */
export type LspServerState = "available" | "not_installed" | "disabled" | "unknown";

export interface LspStatus {
  languages: Record<string, LspServerState>;
  /** The running shell container the servers run in, when there is one. */
  container_id?: string;
}

export async function fetchLspStatus(channelId: string): Promise<LspStatus> {
  const res = await apiFetch(`${getApiUrl()}/api/channels/${channelId}/lsp/status`);
  if (!res.ok) throw new Error(`Failed to fetch language server status: ${res.statusText}`);
  return res.json();
}

/** Opens the socket to the channel's language server for language: one
 *  JSON-RPC message per text frame. */
export function openLspSocket(channelId: string, language: string): WebSocket {
  return new WebSocket(`${getWsUrl()}/api/channels/${channelId}/lsp?language=${encodeURIComponent(language)}`, wsProtocols());
}
