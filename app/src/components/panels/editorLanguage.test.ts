import { describe, expect, it } from "vitest";
import { type LangId, langIdFor, shebangLangId } from "./editorLanguage";

describe("langIdFor", () => {
  it.each<[string, LangId | null]>([
    ["src/app.js", "javascript"],
    ["a.mjs", "javascript"],
    ["a.ts", "typescript"],
    ["lib/types.mts", "typescript"],
    ["config.cts", "typescript"],
    ["src/App.tsx", "tsx"],
    ["cmd/loop/main.go", "go"],
    ["a.py", "python"],
    ["a.jsonl", "json"],
    ["README.md", "markdown"],
    ["a.scss", "css"],
    ["icon.svg", "html"],
    [".github/ci.yml", "yaml"],
    ["src/main.rs", "rust"],
    ["schema.sql", "sql"],
    ["Cargo.toml", "toml"],
    ["scripts/build.sh", "shell"],
    ["a.zsh", "shell"],
    ["home/.bashrc", "shell"],
    [".zshrc", "shell"],
    ["container/Dockerfile", "dockerfile"],
    ["Dockerfile.dev", "dockerfile"],
    ["container/chrome.Dockerfile", "dockerfile"],
    ["Containerfile", "dockerfile"],
    ["test/component/features/chat.feature", "gherkin"],
    ["hello/main.blood", "blood"],
    ["package.blood", "blood"],
    [".dockerignore", null],
    ["Makefile", null],
    ["notes.txt", null],
    ["", null],
  ])("%s → %s", (path, want) => {
    expect(langIdFor(path)).toBe(want);
  });

  it.each<[string, string, LangId | null]>([
    ["dev", "#!/usr/bin/env bash\nset -e\n", "shell"],
    ["run", "#!/bin/sh", "shell"],
    ["tool.cgi", "#!/usr/bin/python3.13\n", "python"],
    ["Makefile", "#!/usr/bin/env node\n", "javascript"],
    // The name wins over the #! line.
    ["a.py", "#!/bin/bash\n", "python"],
    ["notes.txt", "hello\n", null],
  ])("%s starting %j → %s", (path, content, want) => {
    expect(langIdFor(path, content)).toBe(want);
  });
});

describe("shebangLangId", () => {
  it.each<[string, LangId | null]>([
    ["#!/bin/bash", "shell"],
    ["#! /bin/zsh -f\n", "shell"],
    ["#!/usr/bin/env -S bash -e\n", "shell"],
    ["#!/usr/bin/env LANG=C ksh\n", "shell"],
    ["#!/usr/bin/env python3\n", "python"],
    ["#!/usr/local/bin/node", "javascript"],
    ["#!/usr/bin/env\n", null],
    ["#!/usr/bin/perl\n", null],
    ["#!\n", null],
    ["echo hi\n#!/bin/bash", null],
    ["", null],
  ])("%j → %s", (content, want) => {
    expect(shebangLangId(content)).toBe(want);
  });
});
