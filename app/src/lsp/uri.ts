// file:// URIs for paths the language servers see: the project is mounted
// at the same path in the shell container, so a host path is the server's.

// Path characters left as they are, as Go's url package leaves them.
const PLAIN = /[A-Za-z0-9\-_.~$&+,/:;=@]/;

/** The file:// URI of an absolute path. */
export function pathToUri(path: string): string {
  let out = "file://";
  for (const ch of path) out += PLAIN.test(ch) ? ch : encodeURIComponent(ch);
  return out;
}

/** The absolute path a file:// URI names, however the server escaped it;
 *  null for another scheme. */
export function uriToPath(uri: string): string | null {
  if (!uri.startsWith("file://")) return null;
  const path = uri.slice("file://".length);
  try {
    return decodeURIComponent(path);
  } catch {
    return path;
  }
}
