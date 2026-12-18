import { apiFetch, getApiUrl } from "./api";

// The Database panel's reads of a SQLite file in one of a channel's folders.
// The daemon opens the file read-only: a statement that would change it is
// refused.

/** A database file: its root's index and its path under that root. */
export interface DbTarget {
  root: number;
  path: string;
}

export interface DbColumn {
  name: string;
  /** Its declared type; absent for a column declared without one. */
  type?: string;
  not_null?: boolean;
  default?: string | null;
  /** Its place in the primary key, from 1; 0 or absent if it isn't in it. */
  pk?: number;
  /** 1 for a virtual table's hidden column, 2 or 3 for a generated one. */
  hidden?: number;
}

export interface DbForeignKey {
  from: string;
  table: string;
  to: string;
}

export interface DbObject {
  type: "table" | "view" | "index" | "trigger";
  name: string;
  /** The table an index or trigger is on. */
  table?: string;
  sql?: string;
  columns?: DbColumn[];
  foreign_keys?: DbForeignKey[];
  index_columns?: string[];
  unique?: boolean;
  /** Why its details couldn't be read, such as a module this SQLite lacks. */
  error?: string;
}

export interface DbSchema {
  objects: DbObject[];
}

/** A blob, as its size and the hex of its first bytes. */
export interface DbBlob {
  $blob: number;
  hex: string;
}

/** Text too long to send whole: its start and its full length. */
export interface DbLongText {
  $text: string;
  size: number;
}

/** A value: null, a number, text (with big integers and NaN as text), or a blob or long text. */
export type DbValue = null | number | string | DbBlob | DbLongText;

export interface DbResult {
  columns: { name: string; type?: string }[];
  rows: DbValue[][];
  /** Another row follows the last one sent. */
  more: boolean;
  elapsed_ms: number;
}

export interface DbPage extends DbResult {
  /** The rows the filter matches. */
  total: number;
}

export interface DbRowsQuery {
  table: string;
  where?: string;
  order?: string;
  desc?: boolean;
  offset?: number;
  limit?: number;
}

/** The kinds of query an export runs: a table's rows, or a statement's. */
export type DbExportQuery = { sql: string } | { table: string; where?: string; order?: string; desc?: boolean };

function dbUrl(channelId: string, route: string, target: DbTarget, extra: Record<string, string> = {}): string {
  const params = new URLSearchParams({ path: target.path, ...extra });
  if (target.root > 0) params.set("root", String(target.root));
  return `${getApiUrl()}/api/channels/${channelId}/db/${route}?${params}`;
}

/** The daemon's error text, which says what's wrong with the statement. */
async function failure(res: Response): Promise<Error> {
  return new Error((await res.text()).trim() || res.statusText);
}

async function readJSON<T>(res: Response): Promise<T> {
  if (!res.ok) throw await failure(res);
  return res.json();
}

function post(url: string, body: unknown, signal?: AbortSignal): Promise<Response> {
  return apiFetch(url, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body), signal });
}

// Each call takes a signal: aborting it drops the request, and the daemon
// stops the query it was running.

export async function fetchDbSchema(channelId: string, target: DbTarget, signal?: AbortSignal): Promise<DbSchema> {
  return readJSON(await apiFetch(dbUrl(channelId, "schema", target), { signal }));
}

export async function fetchDbRows(channelId: string, target: DbTarget, q: DbRowsQuery, signal?: AbortSignal): Promise<DbPage> {
  const extra: Record<string, string> = { table: q.table };
  if (q.where) extra.where = q.where;
  if (q.order) extra.order = q.order;
  if (q.desc) extra.dir = "desc";
  if (q.offset) extra.offset = String(q.offset);
  if (q.limit) extra.limit = String(q.limit);
  return readJSON(await apiFetch(dbUrl(channelId, "rows", target, extra), { signal }));
}

/** Runs one statement; limit caps the rows returned (the daemon caps it too). */
export async function runDbQuery(channelId: string, target: DbTarget, sql: string, limit?: number, signal?: AbortSignal): Promise<DbResult> {
  return readJSON(await post(dbUrl(channelId, "query", target), { sql, limit }, signal));
}

/** Every row of a table, or of a statement's result, as CSV. */
export async function exportDbCsv(channelId: string, target: DbTarget, q: DbExportQuery, signal?: AbortSignal): Promise<Blob> {
  const res = await post(dbUrl(channelId, "export", target), q, signal);
  if (!res.ok) throw await failure(res);
  return res.blob();
}
