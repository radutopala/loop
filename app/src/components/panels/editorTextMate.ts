import { StreamLanguage, type StringStream } from "@codemirror/language";
import { createJavaScriptRegexEngine } from "@shikijs/engine-javascript";
import { INITIAL, type IRawGrammar, type IToken, Registry, type StateStack } from "@shikijs/vscode-textmate";

/** The highlighting style of each TextMate scope, the more specific scopes
 *  before the ones they start with. null leaves the text unstyled. */
const SCOPE_STYLES: Array<[scope: string, style: string | null]> = [
  // An interpolated expression sits inside its string's scope.
  ["meta.embedded", null],
  ["punctuation.section.embedded", "escape"],
  ["punctuation.definition.annotation", "annotation"],
  ["comment.line.documentation", "docComment"],
  ["comment", "comment"],
  ["constant.character.escape", "escape"],
  ["constant.character", "string"],
  ["constant.numeric", "number"],
  ["constant.language", "bool"],
  ["string", "string"],
  ["keyword.operator", "operator"],
  ["keyword", "keyword"],
  ["storage", "keyword"],
  ["variable.language", "self"],
  ["variable.interpolation", "variableName.special"],
  ["variable.other.enummember", "propertyName"],
  ["variable", "variableName"],
  ["support.type", "typeName"],
  ["entity.name.type", "typeName"],
  ["entity.name.function", "variableName.function"],
  ["entity.name.attribute", "annotation"],
];

/** The style of a token from its scopes, outermost first: the innermost
 *  scope with a style decides. */
export function scopeStyle(scopes: string[]): string | null {
  for (const scope of [...scopes].reverse()) {
    const found = SCOPE_STYLES.find(([prefix]) => scope === prefix || scope.startsWith(`${prefix}.`));
    if (found) return found[1];
  }
  return null;
}

interface LineState {
  /** The grammar's state at the end of the last line read. */
  stack: StateStack;
  /** The current line's tokens, and the next one to hand out. */
  tokens: IToken[];
  next: number;
}

/** A CodeMirror language that highlights with a TextMate grammar, one that
 *  includes no other grammars. */
export function textMateLanguage(raw: IRawGrammar): StreamLanguage<LineState> {
  const engine = createJavaScriptRegexEngine();
  const onigLib = { createOnigScanner: engine.createScanner, createOnigString: engine.createString };
  const grammar = new Registry({ onigLib, loadGrammar: () => raw }).loadGrammar(raw.scopeName)!;
  // TextMate grammars work on whole lines, stream parsers token by token:
  // a line is tokenized when the stream is at its start.
  const readLine = (line: string, state: LineState) => {
    const { tokens, ruleStack } = grammar.tokenizeLine(line, state.stack);
    state.stack = ruleStack;
    state.tokens = tokens;
    state.next = 0;
  };
  return StreamLanguage.define<LineState>({
    name: raw.name,
    startState: () => ({ stack: INITIAL, tokens: [], next: 0 }),
    copyState: (state) => ({ ...state }),
    blankLine: (state) => readLine("", state),
    token(stream: StringStream, state: LineState) {
      if (stream.sol()) readLine(stream.string, state);
      const token = state.tokens[state.next++]!;
      stream.pos = Math.min(token.endIndex, stream.string.length);
      return scopeStyle(token.scopes);
    },
    languageData: { commentTokens: { line: "//" } },
  });
}
