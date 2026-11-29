import { describe, expect, it } from "vitest";
import { FILE_CHOOSER_MAX_BYTES, fileChooserProblem, NO_FILE_CHOOSERS, type PageFileChooser, readChosenFiles, toBase64, withFileChooser, withoutFileChooser } from "./browserFileChooser";

const on = (target_id: string, multiple = false): PageFileChooser => ({ target_id, multiple });

describe("withFileChooser / withoutFileChooser", () => {
  it("keeps one chooser per tab, the latest winning", () => {
    let c = withFileChooser(NO_FILE_CHOOSERS, on("t1"));
    c = withFileChooser(c, on("t2"));
    c = withFileChooser(c, on("t1", true));
    expect([...c.keys()]).toEqual(["t1", "t2"]);
    expect(c.get("t1")?.multiple).toBe(true);
    expect(NO_FILE_CHOOSERS.size).toBe(0);
  });

  it("drops a tab's chooser and leaves the others", () => {
    const both = withFileChooser(withFileChooser(NO_FILE_CHOOSERS, on("t1")), on("t2"));
    const c = withoutFileChooser(both, "t1");
    expect([...c.keys()]).toEqual(["t2"]);
    expect([...both.keys()]).toEqual(["t1", "t2"]);
  });

  it("keeps a target ID that names an object property as a plain key", () => {
    const c = withFileChooser(withFileChooser(NO_FILE_CHOOSERS, on("__proto__")), on("constructor", true));
    expect([...c.keys()]).toEqual(["__proto__", "constructor"]);
    expect(c.get("constructor")?.multiple).toBe(true);
    expect(withoutFileChooser(NO_FILE_CHOOSERS, "hasOwnProperty")).toBe(NO_FILE_CHOOSERS);
  });

  it("returns the same map when the tab had no chooser, so state does not change", () => {
    const c = withFileChooser(NO_FILE_CHOOSERS, on("t1"));
    expect(withoutFileChooser(c, "t9")).toBe(c);
  });
});

describe("fileChooserProblem", () => {
  it.each<[string, number[], string | null]>([
    ["nothing picked", [], null],
    ["right at the limit", [FILE_CHOOSER_MAX_BYTES - 1, 1], null],
    ["one byte over, across files", [FILE_CHOOSER_MAX_BYTES, 1], "The files are over the 20 MB limit."],
  ])("%s", (_, sizes, want) => {
    expect(fileChooserProblem(sizes.map((size) => ({ size })))).toBe(want);
  });
});

describe("toBase64", () => {
  it.each<[string, number[], string]>([
    ["empty", [], ""],
    ["text", [104, 105], "aGk="],
    ["every byte value", [0, 127, 128, 255], "AH+A/w=="],
  ])("%s", (_, bytes, want) => {
    expect(toBase64(new Uint8Array(bytes))).toBe(want);
  });

  it("encodes a file bigger than one chunk without overflowing the stack", () => {
    const bytes = new Uint8Array(0x8000 * 3 + 5).map((_, i) => i % 256);
    expect(toBase64(bytes)).toBe(Buffer.from(bytes).toString("base64"));
  });
});

describe("readChosenFiles", () => {
  it("reads each file's name, type and bytes", async () => {
    const files = [new File(["hi"], "a.txt", { type: "text/plain" }), new File([new Uint8Array([255])], "b.bin")];
    expect(await readChosenFiles(files)).toEqual([
      { name: "a.txt", type: "text/plain", data: "aGk=" },
      { name: "b.bin", type: "", data: "/w==" },
    ]);
  });
});
