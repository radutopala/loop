import DOMPurify, { type DOMPurify as Purifier } from "dompurify";
import { Marked, TextRenderer } from "marked";
import { inAppHref } from "./messageLinks";

/** URL attributes (href, src, …) keep only these schemes and in-document
 *  #fragments; relative and other URLs are dropped. */
const ALLOWED_URI = /^(?:(?:https?|mailto|loop):|#)/i;

/** Rendered ids carry this prefix, as GitHub's do: an id the document names
 *  can't clobber a property of the page (DOMPurify drops such ids), and its
 *  #fragment links point at the prefixed id. */
export const ID_PREFIX = "user-content-";

/** Everything a GitHub heading slug drops: what isn't a letter, a mark, a
 *  digit, a connector (_), a space or a hyphen. */
const SLUG_DROPS = /[^\p{L}\p{M}\p{N}\p{Pc} -]/gu;

const ENTITIES: Record<string, string> = { "&amp;": "&", "&lt;": "<", "&gt;": ">", "&quot;": '"', "&#39;": "'" };

/** GitHub's slug of a heading's text: lowercased, without punctuation, each
 *  space a hyphen. The text may hold the entities marked leaves escaped. */
export function headingSlug(text: string): string {
  const plain = text.replace(/&(?:amp|lt|gt|quot|#39);/g, (e) => ENTITIES[e]!);
  return plain.trim().toLowerCase().replace(SLUG_DROPS, "").replace(/ /g, "-");
}

/** Hands out a document's heading ids: a repeated slug gets -1, -2, … as on
 *  GitHub. */
export function createSlugger(): (slug: string) => string {
  const seen = new Map<string, number>();
  return (slug) => {
    let id = slug;
    let n = seen.get(slug) ?? 0;
    while (seen.has(id)) id = `${slug}-${++n}`;
    seen.set(slug, n);
    seen.set(id, 0);
    return id;
  };
}

/** A heading's plain text, for its slug: what it reads, without raw HTML. */
const headingText = new TextRenderer();
headingText.html = () => "";

/** Markdown to HTML, with an id on each heading (counted per document). */
function renderMarkdown(md: string): string {
  const slug = createSlugger();
  const marked = new Marked({
    renderer: {
      heading({ tokens, depth }) {
        const id = slug(headingSlug(this.parser.parseInline(tokens, headingText)));
        return `<h${depth} id="${id}">${this.parser.parseInline(tokens)}</h${depth}>\n`;
      },
    },
  });
  return marked.parse(md, { async: false }) as string;
}

let purifier: Purifier | null = null;

// A purifier of our own, created on first use: mermaid adds and removes hooks
// on the shared default instance, and nothing here may touch window at import
// time.
function getPurifier(): Purifier {
  if (purifier) return purifier;
  const p = DOMPurify(window);
  // Before DOMPurify checks an id against the page's properties.
  p.addHook("uponSanitizeAttribute", (_node, data) => {
    if (data.attrName === "id" && data.attrValue !== "") data.attrValue = ID_PREFIX + data.attrValue;
  });
  p.addHook("afterSanitizeAttributes", (node) => {
    const href = node.getAttribute("href");
    if (node.tagName !== "A" || href === null) return;
    // An in-document link stays on the page, at its prefixed id.
    if (href.startsWith("#")) {
      if (href.length > 1) node.setAttribute("href", `#${ID_PREFIX}${href.slice(1)}`);
      node.removeAttribute("target");
      node.removeAttribute("rel");
      return;
    }
    // A loop://channel/ link moves the page's hash, as it does in the chat.
    const inApp = inAppHref(href);
    if (inApp) {
      node.setAttribute("href", inApp);
      node.removeAttribute("target");
      node.removeAttribute("rel");
      return;
    }
    node.setAttribute("target", "_blank");
    node.setAttribute("rel", "noopener noreferrer");
  });
  purifier = p;
  return p;
}

/**
 * Renders markdown to HTML that is safe for dangerouslySetInnerHTML: no
 * scripts or event handlers, links only to http(s), mailto and loop URLs,
 * each opening outside the page (a loop://channel/ link opens in the app),
 * and to the document's own headings, whose ids are GitHub's slugs.
 */
export function renderMarkdownSafe(md: string): string {
  return getPurifier().sanitize(renderMarkdown(md), { ALLOWED_URI_REGEXP: ALLOWED_URI });
}

/**
 * Follows a click on a rendered #fragment link within the nearest element
 * around it that has the target, instead of moving the page's hash, which
 * the app routes by. Another click is left alone.
 */
export function followFragmentLink(e: MouseEvent): void {
  const a = e.target instanceof Element ? e.target.closest(`a[href^="#${ID_PREFIX}"]`) : null;
  if (!a) return;
  e.preventDefault();
  const id = fragmentId(a.getAttribute("href")!.slice(1));
  for (let el = a.parentElement; el; el = el.parentElement) {
    const target = Array.from(el.querySelectorAll("[id]")).find((t) => t.id === id);
    if (target) {
      target.scrollIntoView();
      return;
    }
  }
}

/** The id a fragment names: percent-decoded, or as written when it isn't
 *  valid percent-encoding. */
function fragmentId(fragment: string): string {
  try {
    return decodeURIComponent(fragment);
  } catch {
    return fragment;
  }
}
