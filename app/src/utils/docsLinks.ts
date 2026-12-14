/** Where the docs in the repo's docs/ folder are published. */
export const DOCS_BASE_URL = "https://radutopala.github.io/loop/";

/** A docs page named as `docs/<page>.md`, with an optional `#anchor`. */
const DOC_REF = /docs\/([a-z0-9-]+)\.md(#[a-z0-9-]+)?/g;

export type DocsPart = { text: string; url?: string };

/** docsUrl returns the published URL of docs/<page>.md, at anchor. */
export function docsUrl(page: string, anchor = ""): string {
  return `${DOCS_BASE_URL}${page}/${anchor}`;
}

/**
 * splitDocsLinks splits text into plain parts and the docs pages it names,
 * each part of a page carrying its published URL.
 */
export function splitDocsLinks(text: string): DocsPart[] {
  const parts: DocsPart[] = [];
  let last = 0;
  for (const m of text.matchAll(DOC_REF)) {
    if (m.index > last) parts.push({ text: text.slice(last, m.index) });
    parts.push({ text: m[0], url: docsUrl(m[1]!, m[2]) });
    last = m.index + m[0].length;
  }
  if (last < text.length) parts.push({ text: text.slice(last) });
  return parts;
}
