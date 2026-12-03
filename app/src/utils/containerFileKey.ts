// Editor tab keys for files in an agent container. Root files key as
// `<root>:<rel>` (makePathKey); a container file keys as
// `ctr:<container id>:<absolute path>`. A container id is hex, so the first
// colon after the prefix ends it.

const PREFIX = "ctr:";

export function makeContainerKey(containerId: string, path: string): string {
  return `${PREFIX}${containerId}:${path}`;
}

/** The container and path a tab key names; null for a root file's key. */
export function parseContainerKey(key: string): { containerId: string; path: string } | null {
  if (!key.startsWith(PREFIX)) return null;
  const rest = key.slice(PREFIX.length);
  const colon = rest.indexOf(":");
  if (colon <= 0) return null;
  return { containerId: rest.slice(0, colon), path: rest.slice(colon + 1) };
}

export function isContainerKey(key: string): boolean {
  return parseContainerKey(key) !== null;
}
