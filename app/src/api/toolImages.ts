import { apiFetch, getApiUrl } from "./api";

/** An image a tool returned in the channel's chat, by the name its
 *  tool_result gives. */
export async function fetchToolImage(channelId: string, name: string): Promise<Blob> {
  const resp = await apiFetch(`${getApiUrl()}/api/channels/${encodeURIComponent(channelId)}/tool-images/${encodeURIComponent(name)}`);
  if (!resp.ok) throw new Error(await resp.text());
  return resp.blob();
}
