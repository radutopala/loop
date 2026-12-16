// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { createSlugger, followFragmentLink, headingSlug, renderMarkdownSafe } from "./markdownSafe";

// The first link in the rendered markdown.
function firstLink(md: string): HTMLAnchorElement {
  const div = document.createElement("div");
  div.innerHTML = renderMarkdownSafe(md);
  const a = div.querySelector("a");
  if (!a) throw new Error(`no link rendered for ${md}`);
  return a;
}

describe("renderMarkdownSafe", () => {
  it("renders markdown", () => {
    expect(renderMarkdownSafe("# Title\n\n**bold**")).toContain('<h1 id="user-content-title">Title</h1>');
    expect(renderMarkdownSafe("**bold**")).toContain("<strong>bold</strong>");
  });

  it.each([
    ["script tag", "<script>alert(1)</script>", "<script"],
    ["onerror", '<img src="https://example.com/x.png" onerror="alert(1)">', "onerror"],
    ["onclick", '<a href="https://example.com" onclick="alert(1)">x</a>', "onclick"],
    ["onload", '<svg onload="alert(1)"></svg>', "onload"],
    ["iframe", '<iframe src="https://example.com"></iframe>', "<iframe"],
    ["javascript in raw html", '<a href="javascript:alert(1)">x</a>', "javascript:"],
  ])("strips %s", (_name, md, banned) => {
    expect(renderMarkdownSafe(md).toLowerCase()).not.toContain(banned);
  });

  it("keeps an image's data: URI, as the README's inlined diagram has", () => {
    const src = "data:image/svg+xml;base64,PHN2Zy8+";
    const div = document.createElement("div");
    div.innerHTML = renderMarkdownSafe(`<img src="${src}" alt="a">`);
    expect(div.querySelector("img")?.getAttribute("src")).toBe(src);
  });

  it.each([
    ["javascript", "[x](javascript:alert(1))"],
    ["file", "[x](file:///etc/passwd)"],
    ["data", "[x](data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==)"],
    ["relative", "[x](../other.md)"],
    ["raw html vbscript", '<a href="vbscript:msgbox(1)">x</a>'],
  ])("drops a %s href", (_name, md) => {
    const html = renderMarkdownSafe(md);
    const div = document.createElement("div");
    div.innerHTML = html;
    for (const a of div.querySelectorAll("a")) expect(a.hasAttribute("href")).toBe(false);
  });

  it.each([
    ["http", "[x](http://example.com/a)", "http://example.com/a"],
    ["https", "[x](https://example.com/a?b=1)", "https://example.com/a?b=1"],
    ["mailto", "[x](mailto:someone@example.com)", "mailto:someone@example.com"],
    ["autolink", "<https://example.com>", "https://example.com"],
    ["other loop link", "[x](loop://settings)", "loop://settings"],
  ])("keeps a %s href, opening outside the page", (_name, md, href) => {
    const a = firstLink(md);
    expect(a.getAttribute("href")).toBe(href);
    expect(a.getAttribute("target")).toBe("_blank");
    expect(a.getAttribute("rel")).toBe("noopener noreferrer");
  });

  it("overrides a raw html link's own target and rel", () => {
    const a = firstLink('<a href="https://example.com" target="_self" rel="opener">x</a>');
    expect(a.getAttribute("target")).toBe("_blank");
    expect(a.getAttribute("rel")).toBe("noopener noreferrer");
  });

  it.each([
    ["channel", "[x](loop://channel/abc)", "#abc"],
    ["message", "[x](loop://channel/abc/42)", "#abc/42"],
  ])("turns a loop %s link into an in-app link", (_name, md, href) => {
    const a = firstLink(md);
    expect(a.getAttribute("href")).toBe(href);
    expect(a.hasAttribute("target")).toBe(false);
    expect(a.hasAttribute("rel")).toBe(false);
  });

  it("keeps images from allowed sources", () => {
    expect(renderMarkdownSafe("![alt](https://example.com/x.png)")).toContain('src="https://example.com/x.png"');
    expect(renderMarkdownSafe("![alt](javascript:alert(1))")).not.toContain("javascript:");
  });

  it("gives each heading its GitHub id, and links to it stay on the page", () => {
    const md = "[Raport](#raport-ore-suplimentare-decembrie-2026)\n\n# Raport ore suplimentare, decembrie 2026\n\n## Notes\n\n## Notes\n\n### Notes";
    const div = document.createElement("div");
    div.innerHTML = renderMarkdownSafe(md);
    expect(Array.from(div.querySelectorAll("h1, h2, h3"), (h) => h.id)).toEqual([
      "user-content-raport-ore-suplimentare-decembrie-2026",
      "user-content-notes",
      "user-content-notes-1",
      "user-content-notes-2",
    ]);
    const a = div.querySelector("a")!;
    expect(a.getAttribute("href")).toBe("#user-content-raport-ore-suplimentare-decembrie-2026");
    expect(a.hasAttribute("target")).toBe(false);
    expect(a.hasAttribute("rel")).toBe(false);
  });

  it("slugs a heading by the text it reads", () => {
    expect(renderMarkdownSafe("# `foo_bar` & *Baz* <b>raw</b>!")).toContain('id="user-content-foo_bar--baz-raw"');
  });

  it("counts repeated headings per document", () => {
    expect(renderMarkdownSafe("# A")).toContain('id="user-content-a"');
    expect(renderMarkdownSafe("# A")).toContain('id="user-content-a"');
  });

  it("prefixes a raw html id, so it can't clobber the page's properties", () => {
    const div = document.createElement("div");
    div.innerHTML = renderMarkdownSafe('<p id="cookie">x</p><a href="#cookie">c</a><a href="#">top</a><span id="">e</span>');
    expect(div.querySelector("p")!.id).toBe("user-content-cookie");
    const [a, top] = div.querySelectorAll("a");
    expect(a!.getAttribute("href")).toBe("#user-content-cookie");
    expect(top!.getAttribute("href")).toBe("#");
    expect(div.querySelector("span")!.getAttribute("id")).toBe("");
  });
});

describe("headingSlug", () => {
  it.each([
    ["Raport ore suplimentare, decembrie 2026", "raport-ore-suplimentare-decembrie-2026"],
    ["foo_bar &amp; Baz!", "foo_bar--baz"],
    ["Ședință: ţară, 日本語 — x", "ședință-ţară-日本語--x"],
    ["  Trim me  ", "trim-me"],
    ["a-b &lt;c&gt; &quot;d&quot; &#39;e&#39;", "a-b-c-d-e"],
    ["!!!", ""],
  ])("%s → %s", (html, want) => {
    expect(headingSlug(html)).toBe(want);
  });
});

describe("createSlugger", () => {
  it("suffixes repeats as GitHub does", () => {
    const slug = createSlugger();
    expect(["a", "a", "a-1", "a", "b"].map(slug)).toEqual(["a", "a-1", "a-1-1", "a-2", "b"]);
  });
});

describe("followFragmentLink", () => {
  // jsdom has no scrollIntoView: each test stubs it.
  function stubScroll(impl: (this: Element) => void = () => {}) {
    const fn = vi.fn(impl);
    Element.prototype.scrollIntoView = fn;
    return fn;
  }

  afterEach(() => {
    document.body.innerHTML = "";
    delete (Element.prototype as Partial<Element>).scrollIntoView;
  });

  function click(target: Element): MouseEvent {
    const e = new MouseEvent("click", { bubbles: true, cancelable: true });
    Object.defineProperty(e, "target", { value: target });
    followFragmentLink(e);
    return e;
  }

  it("scrolls to the heading in the link's own pane", () => {
    document.body.innerHTML = `
      <div id="p1"><h1 id="user-content-x">one</h1></div>
      <div id="p2"><section><a href="#user-content-x"><span>go</span></a></section><h1 id="user-content-x">two</h1></div>`;
    const scrolled: string[] = [];
    stubScroll(function (this: Element) {
      scrolled.push(this.parentElement!.id);
    });
    const e = click(document.querySelector("span")!);
    expect(e.defaultPrevented).toBe(true);
    expect(scrolled).toEqual(["p2"]);
  });

  it.each([
    ["percent-encoded", "#user-content-%C8%9B", "user-content-ț"],
    ["badly percent-encoded", "#user-content-100%", "user-content-100%"],
  ])("finds a %s fragment's target", (_name, href, id) => {
    const h = document.createElement("h1");
    h.id = id;
    const a = document.createElement("a");
    a.setAttribute("href", href);
    document.body.append(h, a);
    const into = stubScroll();
    click(a);
    expect(into.mock.contexts).toEqual([h]);
  });

  it("does nothing for a fragment with no target", () => {
    document.body.innerHTML = `<a href="#user-content-none">x</a>`;
    const into = stubScroll();
    expect(click(document.querySelector("a")!).defaultPrevented).toBe(true);
    expect(into).not.toHaveBeenCalled();
  });

  it.each([
    ["an in-app channel link", '<a href="#abc/42">x</a>'],
    ["an outside link", '<a href="https://example.com">x</a>'],
    ["anything else", "<p>x</p>"],
  ])("leaves %s alone", (_name, html) => {
    document.body.innerHTML = html;
    expect(click(document.body.firstElementChild!).defaultPrevented).toBe(false);
  });

  it("leaves a click on a non-element alone", () => {
    expect(click(document.createTextNode("x") as unknown as Element).defaultPrevented).toBe(false);
  });
});
