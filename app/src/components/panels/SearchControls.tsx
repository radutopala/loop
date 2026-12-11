import type { GrepFile } from "../../api/loopApi";
import { useTheme } from "../../ThemeContext";
import { fonts } from "../../theme";
import { HoverTip } from "../chat/HoverTip";
import { type ContentSearch, contentSummary, highlightParts, MIN_CONTENT_QUERY } from "./contentSearch";

interface SearchToggleProps {
  testId: string;
  label: string;
  tip: string;
  on: boolean;
  onClick: () => void;
  children: React.ReactNode;
}

/** A pressed-or-not button beside the search input. */
function SearchToggle({ testId, label, tip, on, onClick, children }: SearchToggleProps) {
  const { colors } = useTheme();
  return (
    <HoverTip text={tip}>
      <button
        type="button"
        data-testid={testId}
        aria-label={label}
        aria-pressed={on}
        onClick={onClick}
        style={{
          display: "flex",
          alignItems: "center",
          justifyContent: "center",
          minWidth: 20,
          height: 20,
          padding: "0 3px",
          border: `1px solid ${on ? colors.active : "transparent"}`,
          borderRadius: 4,
          background: "none",
          color: on ? colors.active : colors.textDim,
          cursor: "pointer",
          fontSize: 11,
          fontFamily: fonts.mono,
          lineHeight: 1,
          flexShrink: 0,
        }}
      >
        {children}
      </button>
    </HoverTip>
  );
}

export interface SearchInputProps {
  testId: string;
  value: string;
  placeholder: string;
  onChange: (value: string) => void;
  onKeyDown: (e: React.KeyboardEvent<HTMLInputElement>) => void;
}

/** The search input above a list of files. */
export function SearchInput({ testId, value, placeholder, onChange, onKeyDown }: SearchInputProps) {
  const { colors } = useTheme();
  return (
    <input
      data-testid={testId}
      type="search"
      value={value}
      placeholder={placeholder}
      spellCheck={false}
      onChange={(e) => onChange(e.target.value)}
      onKeyDown={onKeyDown}
      style={{
        flex: 1,
        minWidth: 0,
        boxSizing: "border-box",
        padding: "4px 8px",
        fontSize: 11,
        fontFamily: "inherit",
        color: colors.text,
        backgroundColor: colors.bg,
        border: `1px solid ${colors.border}`,
        borderRadius: 5,
        outline: "none",
      }}
    />
  );
}

export interface SearchBarProps {
  /** The input's test id; the toggles' are it with -regex, -case and -contents. */
  testId: string;
  query: string;
  onQuery: (query: string) => void;
  /** The placeholder in name mode and in content mode. */
  placeholders: { names: string; contents: string };
  /** The contents toggle's tip when off and when on. */
  contentsTips: { off: string; on: string };
  contentMode: boolean;
  onContentMode: () => void;
  regex: boolean;
  onRegex: () => void;
  caseSensitive: boolean;
  onCaseSensitive: () => void;
  onKeyDown: (e: React.KeyboardEvent<HTMLInputElement>) => void;
}

/** The search input, with the content search's toggles beside it: regex
 * and match case while it searches contents, and the contents toggle. */
export function SearchBar({ testId, query, onQuery, placeholders, contentsTips, contentMode, onContentMode, regex, onRegex, caseSensitive, onCaseSensitive, onKeyDown }: SearchBarProps) {
  return (
    <div style={{ display: "flex", alignItems: "center", gap: 4, padding: "2px 8px 4px", flexShrink: 0 }}>
      <SearchInput testId={testId} value={query} placeholder={contentMode ? placeholders.contents : placeholders.names} onChange={onQuery} onKeyDown={onKeyDown} />
      {contentMode && (
        <>
          <SearchToggle
            testId={`${testId}-regex`}
            label="Regular expression"
            tip={regex ? "Regular expression: on\nThe query is a regular expression" : "Regular expression: off\nThe query matches as typed"}
            on={regex}
            onClick={onRegex}
          >
            .*
          </SearchToggle>
          <SearchToggle
            testId={`${testId}-case`}
            label="Match case"
            tip={caseSensitive ? "Match case: on\nUpper and lower case must match" : "Match case: off\nCase is ignored"}
            on={caseSensitive}
            onClick={onCaseSensitive}
          >
            Aa
          </SearchToggle>
        </>
      )}
      <SearchToggle
        testId={`${testId}-contents`}
        label="Search in file contents"
        tip={`Search in file contents: ${contentMode ? `on\n${contentsTips.on}` : `off\n${contentsTips.off}`}`}
        on={contentMode}
        onClick={onContentMode}
      >
        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <line x1="4" y1="6" x2="20" y2="6" />
          <line x1="4" y1="12" x2="14" y2="12" />
          <line x1="4" y1="18" x2="11" y2="18" />
          <circle cx="18" cy="16" r="3" />
          <line x1="20.2" y1="18.2" x2="22" y2="20" />
        </svg>
      </SearchToggle>
    </div>
  );
}

/** How a result file shows: its key (what selectedPath holds for it), its
 * name, and where it is. */
export interface ResultFileLabel {
  key: string;
  name: string;
  where: string;
}

interface ContentResultsProps {
  content: ContentSearch;
  activeHit: number;
  selectedPath: string | null;
  label: (file: GrepFile) => ResultFileLabel;
  onHover: (index: number) => void;
  onOpen: (index: number) => void;
  onPromote: (key: string) => void;
}

/** The content search's matches, grouped by file: the file's name and
 * where it is, then each matching line with the match marked. */
export function ContentResults({ content, activeHit, selectedPath, label, onHover, onOpen, onPromote }: ContentResultsProps) {
  const { colors } = useTheme();
  const note = (text: string, testId?: string, color = colors.textDim) => (
    <div data-testid={testId} style={{ padding: "4px 8px", color, fontSize: 11 }}>
      {text}
    </div>
  );
  if (content.state === "idle") return note(`Type at least ${MIN_CONTENT_QUERY} characters`);
  if (content.state === "searching") return note("Searching…", "content-search-status");
  if (content.state === "error") return note(content.message, "content-search-error", colors.error);
  const { result } = content;
  if (result.files.length === 0) return note("Nothing matches", "content-search-status");
  let index = 0;
  return (
    <>
      {result.files.map((file) => {
        const { key, name, where } = label(file);
        return (
          <div key={key} data-testid="content-search-file" data-path={key}>
            <div
              style={{
                display: "flex",
                alignItems: "baseline",
                gap: 6,
                padding: "4px 8px 1px",
                fontSize: 12,
                fontFamily: fonts.mono,
                color: key === selectedPath ? colors.active : colors.textLight,
                whiteSpace: "nowrap",
              }}
            >
              <span style={{ flexShrink: 0, fontWeight: 600 }}>{name}</span>
              <span style={{ flex: 1, minWidth: 0, overflow: "hidden", textOverflow: "ellipsis", color: colors.textDim, fontSize: 11 }}>{where}</span>
              <span style={{ flexShrink: 0, color: colors.textDim, fontSize: 10 }}>{file.matches.length}</span>
            </div>
            {file.matches.map((m) => {
              const i = index++;
              const active = i === activeHit;
              const [before, match, after] = highlightParts(m.text, m.column, m.length);
              return (
                <button
                  key={`${m.line}:${m.column}`}
                  type="button"
                  data-testid="content-search-match"
                  data-line={m.line}
                  aria-selected={active}
                  onClick={() => onOpen(i)}
                  onDoubleClick={() => onPromote(key)}
                  onMouseEnter={() => onHover(i)}
                  style={{
                    display: "flex",
                    alignItems: "baseline",
                    gap: 6,
                    width: "100%",
                    padding: "1px 8px 1px 16px",
                    border: "none",
                    background: active ? colors.hoverBg : "none",
                    color: colors.text,
                    cursor: "pointer",
                    fontSize: 11,
                    fontFamily: fonts.mono,
                    textAlign: "left",
                    whiteSpace: "pre",
                  }}
                >
                  <span style={{ flexShrink: 0, minWidth: 28, textAlign: "right", color: colors.textDim }}>{m.line}</span>
                  <span style={{ minWidth: 0, overflow: "hidden", textOverflow: "ellipsis" }}>
                    {before.trimStart()}
                    <mark style={{ background: colors.selectedBg, color: colors.textLight, borderRadius: 2 }}>{match}</mark>
                    {after}
                  </span>
                </button>
              );
            })}
          </div>
        );
      })}
      {note(contentSummary(result), "content-search-summary")}
    </>
  );
}
