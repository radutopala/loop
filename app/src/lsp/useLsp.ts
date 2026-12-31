import type { Extension } from "@codemirror/state";
import { useEffect, useMemo, useState, useSyncExternalStore } from "react";
import { checkFilesExist, type EditorConfig, type RootEntry } from "../api/files";
import { makePathKey, parsePathKey } from "../components/panels/EditorFileTree";
import { type LangId, langIdFor } from "../components/panels/editorLanguage";
import { makeContainerKey, parseContainerKey } from "../utils/containerFileKey";
import { type LspConnection, type LspConnectionState, type LspConnections, type LspProgress, lspConnections } from "./connection";
import { lspEditorExtension } from "./editorExtension";
import { pathToUri } from "./uri";

/** The languages the editor has servers for, and their servers. */
export const LSP_SERVER_NAMES: Record<string, string> = { blood: "blood lsp", go: "gopls", python: "basedpyright", rust: "rust-analyzer", typescript: "tsgo" };

/** The server language of each editor language with one: one server takes
 *  TypeScript and JavaScript. */
const SERVER_LANGUAGES: Partial<Record<LangId, string>> = {
  blood: "blood",
  go: "go",
  python: "python",
  rust: "rust",
  typescript: "typescript",
  tsx: "typescript",
  javascript: "typescript",
};

/** The files that mark a project's directory, for a server that reads only
 *  the project at its workspace root and finds none in the directories
 *  below it. The first name found wins, whichever is nearer the file. */
const PROJECT_FILES: Record<string, string[]> = { blood: ["workspace.blood", "package.blood"] };

/** The LSP languageId of files whose extension says more than their
 *  server's language; any other file's is its server's language. */
const DOCUMENT_LANGUAGES: Record<string, string> = {
  tsx: "typescriptreact",
  js: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  jsx: "javascriptreact",
};

/** The server language of a file's name, when the config runs its server. */
export function lspLanguage(fileName: string, config: EditorConfig): string | null {
  const lang = langIdFor(fileName);
  const server = lang ? SERVER_LANGUAGES[lang] : undefined;
  if (!server || !config.code_intelligence) return null;
  return config.language_servers[server] === false ? null : server;
}

/** The languageId a file is opened on its server with. */
export function lspDocumentLanguage(fileName: string, language: string): string {
  const ext = fileName.slice(fileName.lastIndexOf(".") + 1).toLowerCase();
  return DOCUMENT_LANGUAGES[ext] ?? language;
}

/** The absolute path a tab shows, as the server sees it: a file under one
 *  of the channel's directories, which the shell container mounts at the
 *  same paths, or one in the server's shell container. */
export function tabServerPath(tab: string, roots: RootEntry[], containerId: string | null): string | null {
  const ctr = parseContainerKey(tab);
  if (ctr) return ctr.containerId === containerId ? ctr.path : null;
  const { rootIndex, relativePath } = parsePathKey(tab);
  const root = roots.find((r) => r.index === rootIndex);
  return root ? `${root.path}/${relativePath}` : null;
}

/** The servers' workspace folders: the channel's directory, then each extra
 *  one not already inside a folder before it. */
export function workspaceFolders(rootPath: string, roots: RootEntry[]): string[] {
  const out = [rootPath];
  for (const r of roots) {
    if (!out.some((f) => r.path === f || r.path.startsWith(`${f}/`))) out.push(r.path);
  }
  return out;
}

/** The directories from the file's up to dir, which holds it. */
export function directoriesUpTo(file: string, dir: string): string[] {
  const out: string[] = [];
  let d = file;
  while (d !== dir) {
    d = d.slice(0, d.lastIndexOf("/"));
    out.push(d);
  }
  return out;
}

/** The directory of the project holding a file, no higher than dir: the
 *  nearest with the first of the names given, else with the next one.
 *  Null when there is none. */
async function findProject(channelId: string, file: string, dir: string, names: string[], filesExist: typeof checkFilesExist): Promise<string | null> {
  const dirs = directoriesUpTo(file, dir);
  const results = await filesExist(
    channelId,
    names.flatMap((name) => dirs.map((d) => `${d}/${name}`)),
  );
  const found = results.find((r) => r.exists);
  return found ? found.path.slice(0, found.path.lastIndexOf("/")) : null;
}

/** The tab key for a path the server points to: under a root (the deepest
 *  one holding it), else a file in its shell container. */
export function tabForServerPath(path: string, roots: RootEntry[], containerId: string | null): string | null {
  let best: RootEntry | null = null;
  for (const r of roots) {
    if (path.startsWith(`${r.path}/`) && (!best || r.path.length > best.path.length)) best = r;
  }
  if (best) return makePathKey(best.index, path.slice(best.path.length + 1));
  return containerId ? makeContainerKey(containerId, path) : null;
}

const noop = () => () => {};

export interface UseLspOptions {
  channelId: string;
  /** The channel's directory: the servers' workspace root, but for those
   *  rooted at the shown file's project. */
  rootPath: string;
  roots: RootEntry[];
  config: EditorConfig;
  /** The tab shown. */
  selectedPath: string | null;
  openFile: (tab: string) => void;
  navRecord: () => void;
  connections?: LspConnections;
  filesExist?: typeof checkFilesExist;
}

export interface LspView {
  /** The shown file's code intelligence, for its editor. */
  extension: Extension | null;
  /** The shown file's server. */
  connection: LspConnection | null;
  state: LspConnectionState | null;
  /** What the shown file's server is busy with, worded for the editor:
   *  starting, or work it reports. Null when it's idle. */
  activity: string | null;
}

/** The editor's words for what a server is busy with, or null. */
export function lspActivity(server: string, state: LspConnectionState | null, progress: LspProgress | null): string | null {
  if (state === "connecting") return `Starting ${server}…`;
  if (state !== "ready" || !progress) return null;
  let text = `${server}: ${progress.title}`;
  if (progress.message) text += ` · ${progress.message}`;
  if (progress.percentage !== undefined) text += ` (${Math.round(progress.percentage)}%)`;
  return text;
}

/** The directory of the project the shown file is in, for a language whose
 *  server needs it: the channel's when the file is in none, null until it's
 *  known. A file in the server's container keeps the last one. */
function useProject(channelId: string, names: string[] | undefined, selectedPath: string | null, rootPath: string, roots: RootEntry[], filesExist: typeof checkFilesExist): string | null {
  const [project, setProject] = useState<{ file: string; path: string } | null>(null);
  const inContainer = !!selectedPath && !!parseContainerKey(selectedPath);
  const file = names && selectedPath && !inContainer ? tabServerPath(selectedPath, roots, null) : null;
  const dir = file && selectedPath ? file.slice(0, -(parsePathKey(selectedPath).relativePath.length + 1)) : null;
  useEffect(() => {
    if (!names || !file || !dir) return;
    let stale = false;
    findProject(channelId, file, dir, names, filesExist)
      .catch(() => null)
      .then((path) => {
        if (!stale) setProject({ file, path: path ?? rootPath });
      });
    return () => {
      stale = true;
    };
  }, [channelId, names, file, dir, rootPath, filesExist]);
  if (inContainer) return project?.path ?? rootPath;
  return project && project.file === file ? project.path : null;
}

/** Code intelligence for an editor pane's shown file. */
export function useLsp({ channelId, rootPath, roots, config, selectedPath, openFile, navRecord, connections = lspConnections, filesExist = checkFilesExist }: UseLspOptions): LspView {
  useEffect(() => connections.hold(channelId), [connections, channelId]);

  const ctr = selectedPath ? parseContainerKey(selectedPath) : null;
  const fileName = selectedPath ? (ctr ? ctr.path : parsePathKey(selectedPath).relativePath) : "";
  const language = selectedPath ? lspLanguage(fileName, config) : null;
  const folders = useMemo(() => workspaceFolders(rootPath, roots), [rootPath, roots]);
  const projectFiles = language ? PROJECT_FILES[language] : undefined;
  const project = useProject(channelId, projectFiles, selectedPath, rootPath, roots, filesExist);
  const connection = useMemo(() => {
    if (!language) return null;
    if (!projectFiles) return connections.get(channelId, language, rootPath, folders);
    return project ? connections.getForProject(channelId, language, project) : null;
  }, [connections, channelId, language, projectFiles, project, rootPath, folders]);
  const subscribe = useMemo(() => (connection ? (l: () => void) => connection.subscribe(l) : noop), [connection]);
  useSyncExternalStore(subscribe, () => connection?.version ?? -1);
  const state = connection?.state ?? null;
  const containerId = connection?.containerId ?? null;

  const path = connection && selectedPath ? tabServerPath(selectedPath, roots, containerId) : null;
  const extension = useMemo(
    () => (connection && path ? lspEditorExtension(connection, pathToUri(path), lspDocumentLanguage(path, connection.language), navRecord) : null),
    [connection, path, navRecord],
  );

  useEffect(() => {
    if (!connection) return;
    connection.setOpener((target) => {
      const tab = tabForServerPath(target, roots, connection.containerId);
      if (!tab) return false;
      openFile(tab);
      return true;
    });
  }, [connection, roots, openFile]);

  const activity = connection ? lspActivity(LSP_SERVER_NAMES[connection.language]!, state, connection.progress) : null;
  return { extension, connection, state, activity };
}
