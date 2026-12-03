import { describe, expect, it } from "vitest";
import { pathToUri, uriToPath } from "./uri";

describe("lsp uris", () => {
  it.each([
    ["/proj/main.go", "file:///proj/main.go"],
    ["/proj dir/a b.go", "file:///proj%20dir/a%20b.go"],
    ["/go/pkg/mod/x/y@v1.2.3/z.go", "file:///go/pkg/mod/x/y@v1.2.3/z.go"],
    ["/p/ä#?.py", "file:///p/%C3%A4%23%3F.py"],
  ])("escapes %s as Go does", (path, uri) => {
    expect(pathToUri(path)).toBe(uri);
    expect(uriToPath(uri)).toBe(path);
  });

  it("reads a path however it was escaped", () => {
    expect(uriToPath("file:///go/pkg/mod/x/y%40v1/z.go")).toBe("/go/pkg/mod/x/y@v1/z.go");
    expect(uriToPath("file:///p/100%.go")).toBe("/p/100%.go");
    expect(uriToPath("untitled:Untitled-1")).toBeNull();
  });
});
