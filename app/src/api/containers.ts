import { apiFetch, getApiUrl } from "./api";

export interface ContainerInfo {
  container_id: string;
  channel_id: string;
  type: "agent" | "shell" | "chrome" | "plugin";
  status: "running" | "stopped" | "pending-removal";
  container_name?: string;
  /** The name of the session the container belongs to; unset when it's gone. */
  channel_name?: string;
  /** The session to open for the container: its own, or for one the sidebar doesn't list (a side chat, a learn pass) the one it belongs to. */
  open_channel_id?: string;
  created_at: string;
  updated_at: string;
  remove_at?: string;
}

export async function fetchContainers(): Promise<ContainerInfo[]> {
  const res = await apiFetch(`${getApiUrl()}/api/containers`);
  if (!res.ok) throw new Error(`Failed to fetch containers: ${res.statusText}`);
  return res.json();
}
