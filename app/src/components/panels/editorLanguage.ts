export type LangId = "javascript" | "typescript" | "tsx" | "go" | "python" | "json" | "markdown" | "css" | "html" | "yaml" | "rust" | "sql" | "toml" | "shell" | "dockerfile" | "gherkin" | "blood";

const BY_EXTENSION: Record<string, LangId> = {
  js: "javascript",
  jsx: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  ts: "typescript",
  mts: "typescript",
  cts: "typescript",
  tsx: "tsx",
  go: "go",
  py: "python",
  pyi: "python",
  json: "json",
  jsonl: "json",
  md: "markdown",
  mdx: "markdown",
  css: "css",
  scss: "css",
  html: "html",
  htm: "html",
  svg: "html",
  yaml: "yaml",
  yml: "yaml",
  rs: "rust",
  sql: "sql",
  toml: "toml",
  sh: "shell",
  bash: "shell",
  zsh: "shell",
  dockerfile: "dockerfile",
  containerfile: "dockerfile",
  feature: "gherkin",
  blood: "blood",
};

const SHELL_FILES = new Set([".bashrc", ".bash_profile", ".zshrc", ".zprofile", ".profile"]);

/** The language of each interpreter a script's #! line can name, its
 *  version left off (python3.13 is python). */
const BY_INTERPRETER: Record<string, LangId> = {
  sh: "shell",
  bash: "shell",
  zsh: "shell",
  ksh: "shell",
  dash: "shell",
  python: "python",
  node: "javascript",
};

/** The language of the interpreter a script's #! line names, itself or as
 *  env's command ("#!/usr/bin/env -S bash -e"). */
export function shebangLangId(content: string): LangId | null {
  if (!content.startsWith("#!")) return null;
  const end = content.indexOf("\n");
  const words = content
    .slice(2, end < 0 ? undefined : end)
    .trim()
    .split(/\s+/);
  let program = words[0]!.slice(words[0]!.lastIndexOf("/") + 1);
  if (program === "env") program = words.slice(1).find((w) => !w.startsWith("-") && !w.includes("=")) ?? "";
  return BY_INTERPRETER[program.replace(/[\d.]+$/, "")] ?? null;
}

/**
 * The language a file is highlighted as, from its name, else from the #!
 * line its content starts with. Dockerfiles are matched by name as well as
 * extension: "Dockerfile", "Containerfile", "Dockerfile.dev" and
 * "chrome.Dockerfile" all count.
 */
export function langIdFor(path: string, content = ""): LangId | null {
  const slash = path.lastIndexOf("/");
  const name = (slash < 0 ? path : path.slice(slash + 1)).toLowerCase();
  if (SHELL_FILES.has(name)) return "shell";
  const base = name.split(".")[0];
  if (base === "dockerfile" || base === "containerfile") return "dockerfile";
  const dot = name.lastIndexOf(".");
  return (dot < 0 ? undefined : BY_EXTENSION[name.slice(dot + 1)]) ?? shebangLangId(content);
}
