import { applyEdits, modify, type ParseError, parse } from "jsonc-parser";
import { apiFetch, getApiUrl } from "./api";

// ── Schema types ──

export interface ConfigSchema {
  type: string;
  properties: Record<string, SchemaProperty>;
}

export interface SchemaProperty {
  type: string;
  title?: string;
  description?: string;
  enum?: any[];
  /** Names for enum values in a dropdown. */
  "x-enum-labels"?: Record<string, string>;
  default?: any;
  minimum?: number;
  maximum?: number;
  pattern?: string;
  items?: SchemaProperty;
  properties?: Record<string, SchemaProperty>;
  additionalProperties?: SchemaProperty;
  "x-section"?: string;
  "x-global-only"?: boolean;
  "x-project-only"?: boolean;
  "x-secret"?: boolean;
  "x-order"?: number;
  "x-step"?: number;
  "x-placeholder"?: string;
  "x-widget"?: string;
  /** The text Loop uses when the field is empty. */
  "x-builtin"?: string;
  /** The sibling field holding a file sent in place of this text. */
  "x-file-field"?: string;
  /** The dir under .loop/ that file is in. */
  "x-file-dir"?: string;
  /** Replaces description in the project settings form. */
  "x-project-description"?: string;
  "x-auto-save"?: boolean;
  "x-mount"?: string;
  "x-mount-source"?: string;
}

export interface ConfigResponse {
  path: string;
  content: Record<string, any> | null;
  raw: string;
  /** The file's text's hash, "" when it's missing: pass it to a save as
   *  baseHash so the save can't overwrite a change made since. */
  hash?: string;
}

// ── API functions ──

export async function fetchConfigSchema(): Promise<ConfigSchema> {
  const res = await apiFetch(`${getApiUrl()}/api/config/schema`);
  if (!res.ok) throw new Error(`Failed to fetch config schema: ${res.statusText}`);
  return res.json();
}

export async function fetchGlobalConfig(): Promise<ConfigResponse> {
  const res = await apiFetch(`${getApiUrl()}/api/config`);
  if (!res.ok) throw new Error(`Failed to fetch global config: ${res.statusText}`);
  return res.json();
}

/** Fired on window after the global config was saved or restored, for views
 *  that follow a setting without a daemon event (dictation). */
export const GLOBAL_CONFIG_SAVED_EVENT = "loop:global-config-saved";

function globalConfigSaved(): void {
  if (typeof window !== "undefined") window.dispatchEvent(new Event(GLOBAL_CONFIG_SAVED_EVENT));
}

/** A save refused because the file changed since its baseHash was read. */
export class ConfigChangedError extends Error {
  constructor() {
    super("The config file changed since it was loaded. Cancel to load the new version, then make your change again.");
    this.name = "ConfigChangedError";
  }
}

/** PUTs content to url, refused when the file no longer has baseHash, and
 *  returns the saved file's hash. */
async function putConfig(url: string, content: string, baseHash: string | undefined, what: string): Promise<string> {
  const res = await apiFetch(url, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ content, base_hash: baseHash }),
  });
  if (res.status === 409) throw new ConfigChangedError();
  if (!res.ok) throw new Error(`Failed to save ${what}: ${res.statusText}`);
  return ((await res.json()) as { hash: string }).hash;
}

export async function saveGlobalConfig(content: string, baseHash?: string): Promise<string> {
  const hash = await putConfig(`${getApiUrl()}/api/config`, content, baseHash, "global config");
  globalConfigSaved();
  return hash;
}

/** raw, a config file's text, with path set to value, or removed when value
 *  is undefined, and everything else, comments too, left as it was. */
export function withConfigValue(raw: string, path: string[], value: unknown): string {
  const text = raw.trim() === "" ? "{}\n" : raw;
  const errors: ParseError[] = [];
  parse(text, errors, { allowTrailingComma: true });
  if (errors.length > 0) throw new Error("the config file doesn't parse; fix it first");
  const eol = text.includes("\r\n") ? "\r\n" : "\n";
  const indent = /\n(\s+)"/.exec(text)?.[1];
  const formattingOptions = { insertSpaces: !indent?.startsWith("\t"), tabSize: indent && !indent.startsWith("\t") ? indent.length : 2, eol };
  return applyEdits(text, modify(text, path, value, { formattingOptions }));
}

/** Sets path in the global config file, leaving the rest of it as it was. */
export async function setGlobalConfigValue(path: string[], value: unknown): Promise<void> {
  const cfg = await fetchGlobalConfig();
  await saveGlobalConfig(withConfigValue(cfg.raw ?? "", path, value), cfg.hash);
}

export async function fetchProjectConfig(channelId: string): Promise<ConfigResponse> {
  const params = new URLSearchParams({ channel_id: channelId });
  const res = await apiFetch(`${getApiUrl()}/api/config/project?${params}`);
  // The body says why, e.g. a config that links outside the project.
  if (!res.ok) throw new Error((await res.text()).trim() || `Failed to fetch project config: ${res.statusText}`);
  return res.json();
}

// ── Prompt Shortcuts ──

export interface PromptShortcut {
  name: string;
  description: string;
  prompt: string;
  /** File the prompt was read from, when the shortcut has a prompt_path. */
  prompt_file?: string;
  /** Config file the shortcut is defined in — pass it back to add/update/delete. */
  scope: "global" | "project";
}

export async function fetchShortcuts(channelId?: string): Promise<PromptShortcut[]> {
  const params = channelId ? `?channel_id=${encodeURIComponent(channelId)}` : "";
  const res = await apiFetch(`${getApiUrl()}/api/shortcuts${params}`);
  if (!res.ok) return [];
  return res.json();
}

// ── Bash Shortcuts ──

export interface BashShortcut {
  name: string;
  description: string;
  command: string;
  /** Config file the shortcut is defined in — pass it back to add/update/delete. */
  scope: "global" | "project";
}

export async function fetchBashShortcuts(channelId?: string): Promise<BashShortcut[]> {
  const params = channelId ? `?channel_id=${encodeURIComponent(channelId)}` : "";
  const res = await apiFetch(`${getApiUrl()}/api/bash-shortcuts${params}`);
  if (!res.ok) return [];
  return res.json();
}

// ── Project config trust ──

/** Whether a project config's host-reaching fields (mounts, gates, envs…) apply. */
export interface ProjectTrustStatus {
  /** The fields apply as written. */
  trusted: boolean;
  /** Those fields as the file has them now, as indented JSON. */
  current: string;
  /** The version last trusted, which applies while untrusted; "" if never. */
  approved: string;
  /** `approved` → `current` as a unified diff (from /dev/null if never trusted); "" while trusted. */
  diff: string;
  /** Identifies `current`; pass it back to trust exactly what was shown. */
  hash: string;
}

export async function fetchProjectTrust(channelId: string): Promise<ProjectTrustStatus> {
  const params = new URLSearchParams({ channel_id: channelId });
  const res = await apiFetch(`${getApiUrl()}/api/config/project/trust?${params}`);
  if (!res.ok) throw new Error(`Failed to fetch project trust: ${res.statusText}`);
  return res.json();
}

/** Thrown when the project config changed after its status was fetched. */
export class ProjectTrustChangedError extends Error {}

export async function trustProjectConfig(channelId: string, hash: string): Promise<void> {
  const params = new URLSearchParams({ channel_id: channelId });
  const res = await apiFetch(`${getApiUrl()}/api/config/project/trust?${params}`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ hash }),
  });
  if (res.status === 409) throw new ProjectTrustChangedError("The project config changed; review it again");
  if (!res.ok) throw new Error(`Failed to trust project config: ${res.statusText}`);
}

export async function saveProjectConfig(channelId: string, content: string, baseHash?: string): Promise<string> {
  const params = new URLSearchParams({ channel_id: channelId });
  return putConfig(`${getApiUrl()}/api/config/project?${params}`, content, baseHash, "project config");
}

// ── Config history ──

export interface ConfigRevisionSummary {
  id: number;
  /** What wrote it: settings, learn, shortcuts, workflows, builtins, restore:<id>, external or initial. */
  source: string;
  created_at: string;
  /** Lines changed from the revision before it. */
  added: number;
  removed: number;
}

export interface ConfigHistory {
  path: string;
  /** Newest first; the first one is what the file holds now, unless it's missing. */
  revisions: ConfigRevisionSummary[];
  /** The file is gone, so even its newest revision can be restored. */
  missing?: boolean;
}

export interface ConfigRevision {
  id: number;
  path: string;
  content: string;
  hash: string;
  source: string;
  created_at: string;
  /** Unified diff from the revision before it, from /dev/null for the oldest, or from the against revision. */
  diff: string;
}

export interface ConfigHistoryFile {
  /** Relative to the .loop dir, with slashes: config.json, templates/x.md, ... */
  file: string;
  revisions: number;
  updated_at: string;
}

export interface ConfigHistoryFiles {
  root: string;
  files: ConfigHistoryFile[];
}

/** The history URL of the global .loop dir, or of the project's when channelId is set, with its query. */
function configHistoryUrl(suffix: string, channelId?: string, file?: string): string {
  const params = new URLSearchParams();
  if (channelId) params.set("channel_id", channelId);
  if (file) params.set("file", file);
  const query = params.toString() ? `?${params}` : "";
  return `${getApiUrl()}/api/config${channelId ? "/project" : ""}/history${suffix}${query}`;
}

/**
 * The global config's history, or the project config's when channelId is
 * set; file names another recorded file of that .loop dir, such as a
 * template under templates/ or a bash shortcut's script.
 */
export async function fetchConfigHistory(channelId?: string, file?: string): Promise<ConfigHistory> {
  const res = await apiFetch(configHistoryUrl("", channelId, file));
  if (!res.ok) throw new Error(`Failed to fetch config history: ${res.statusText}`);
  return res.json();
}

/** The files of the global .loop dir, or the project's when channelId is set, with recorded revisions. */
export async function fetchConfigHistoryFiles(channelId?: string): Promise<ConfigHistoryFiles> {
  const res = await apiFetch(configHistoryUrl("/files", channelId));
  if (!res.ok) throw new Error(`Failed to fetch config history files: ${res.statusText}`);
  return res.json();
}

/** A revision, its diff from the one before it or, when against is set, from that revision of the same file. */
export async function fetchConfigRevision(id: number, against?: number): Promise<ConfigRevision> {
  const query = against === undefined ? "" : `?${new URLSearchParams({ against: String(against) })}`;
  const res = await apiFetch(`${getApiUrl()}/api/config/history/${id}${query}`);
  if (!res.ok) throw new Error(`Failed to fetch config revision: ${res.statusText}`);
  return res.json();
}

/** Writes the revision's content back to its file. */
export async function restoreConfigRevision(id: number): Promise<void> {
  const res = await apiFetch(`${getApiUrl()}/api/config/history/${id}/restore`, { method: "POST" });
  if (!res.ok) throw new Error(`Failed to restore config revision: ${res.statusText}`);
  globalConfigSaved();
}

/** How the history list names what wrote a revision. */
export function configRevisionSourceLabel(source: string): string {
  if (source.startsWith("restore:")) return `Restored #${source.slice("restore:".length)}`;
  switch (source) {
    case "settings":
      return "Settings";
    case "learn":
      return "Learn";
    case "shortcuts":
      return "Shortcuts";
    case "workflows":
      return "Workflows";
    case "builtins":
      return "Built-ins";
    case "external":
      return "Edited outside Loop";
    case "initial":
      return "First seen";
    default:
      return source;
  }
}
