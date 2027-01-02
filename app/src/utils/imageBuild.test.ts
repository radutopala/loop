import { describe, expect, it } from "vitest";
import { failedImageIn, normalizeImageRef } from "./imageBuild";

const failed = (error: string) => `⚠️ The run failed:\n\`\`\`\n${error}\n\`\`\``;

describe("failedImageIn", () => {
  it.each([
    ["an image out of date", failed("image proj:latest is out of date: it was built by loop 1"), "proj:latest"],
    ["an image that failed to build", failed("running: image reg:5000/proj:1 failed to build: E: x"), "reg:5000/proj:1"],
    ["another error", failed("no such image"), null],
    ["an agent quoting it", "image proj:latest is out of date: why?", null],
  ])("finds the image in %s", (_name, content, want) => {
    expect(failedImageIn(content)).toBe(want);
  });
});

describe("normalizeImageRef", () => {
  it.each([
    ["proj", "proj:latest"],
    ["proj:1", "proj:1"],
  ])("makes %s %s", (ref, want) => {
    expect(normalizeImageRef(ref)).toBe(want);
  });
});
