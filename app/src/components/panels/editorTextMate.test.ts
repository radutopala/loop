import { classHighlighter, highlightTree } from "@lezer/highlight";
import { describe, expect, it } from "vitest";
import bloodGrammar from "../../assets/grammars/blood/blood.tmLanguage.json";
import { scopeStyle, textMateLanguage } from "./editorTextMate";

/** The highlighted pieces of a Blood source, as "text:class". */
function highlights(source: string): string[] {
  const out: string[] = [];
  highlightTree(textMateLanguage(bloodGrammar).parser.parse(source), classHighlighter, (from, to, classes) => {
    out.push(`${source.slice(from, to)}:${classes.replaceAll("tok-", "")}`);
  });
  return out;
}

describe("scopeStyle", () => {
  it.each<[string[], string | null]>([
    [["source.blood", "keyword.control.blood"], "keyword"],
    [["source.blood", "keyword.operator.blood"], "operator"],
    [["source.blood", "string.quoted.double.blood", "constant.character.escape.blood"], "escape"],
    [["source.blood", "string.quoted.double.blood", "unknown.scope"], "string"],
    [["source.blood", "string.quoted.double.blood", "meta.embedded.line.blood"], null],
    [["source.blood", "string.quoted.double.blood", "meta.embedded.line.blood", "constant.numeric.blood"], "number"],
    [["source.blood", "stringy"], null],
    [["source.blood"], null],
  ])("%j is %s", (scopes, want) => {
    expect(scopeStyle(scopes)).toBe(want);
  });
});

describe("textMateLanguage", () => {
  it("highlights keywords, types, numbers and comments", () => {
    const got = highlights("/// Doc.\npub fn half(x: u64) -> Rows { x / 2 } // note\n");
    expect(got).toEqual(expect.arrayContaining(["/// Doc.:comment", "pub:keyword", "fn:keyword", "half:variableName", "u64:typeName", "Rows:typeName", "2:number", "// note:comment"]));
  });

  it("highlights an interpolated expression as code, not as its string", () => {
    const got = highlights('let s = "n $' + '{count(1)} end"\n');
    expect(got).toEqual(expect.arrayContaining(['"n :string', "count:variableName", "1:number", ' end":string']));
  });

  it("keeps a string open over lines, blank ones included", () => {
    const got = highlights('let s = """\n  fn one\n\n  fn two\n  """\nfn three() {}\n');
    expect(got).toEqual(expect.arrayContaining(["  fn one:string", "  fn two:string", "fn:keyword", "three:variableName"]));
  });

  it("ends a raw string at its own number of #", () => {
    expect(highlights('r#"a " fn"# fn\n')).toEqual(["r:keyword", '#"a " fn"#:string', "fn:keyword"]);
  });
});
