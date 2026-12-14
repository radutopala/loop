import { describe, expect, it } from "vitest";
import { DOCS_BASE_URL, docsUrl, splitDocsLinks } from "./docsLinks";

describe("docsUrl", () => {
  it("points at the published page, with its anchor", () => {
    expect(docsUrl("pr")).toBe(`${DOCS_BASE_URL}pr/`);
    expect(docsUrl("pr", "#events")).toBe(`${DOCS_BASE_URL}pr/#events`);
  });
});

describe("splitDocsLinks", () => {
  it.each([
    ["no docs page", "Plain text", [{ text: "Plain text" }]],
    ["", "", []],
    [
      "a page with an anchor mid-text",
      "A Go template (see docs/pr.md#your-own-prompts). Empty: built-in.",
      [{ text: "A Go template (see " }, { text: "docs/pr.md#your-own-prompts", url: `${DOCS_BASE_URL}pr/#your-own-prompts` }, { text: "). Empty: built-in." }],
    ],
    [
      "two pages, one at each end",
      "docs/pr.md and docs/review.md",
      [{ text: "docs/pr.md", url: `${DOCS_BASE_URL}pr/` }, { text: " and " }, { text: "docs/review.md", url: `${DOCS_BASE_URL}review/` }],
    ],
    ["a file that isn't a docs page", "Prompt file prompt.md", [{ text: "Prompt file prompt.md" }]],
  ])("splits %s", (_name, text, want) => {
    expect(splitDocsLinks(text)).toEqual(want);
  });
});
