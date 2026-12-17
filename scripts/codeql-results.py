"""Print a CodeQL SARIF file's results, leaving out the dismissed ones.

Usage: codeql-results.py RESULTS.sarif DISMISSED.json SOURCE_ROOT

DISMISSED.json lists the alerts dismissed on GitHub, each by its rule, its
file (as the SARIF names it, relative to SOURCE_ROOT) and the code on the
flagged line, whitespace trimmed. The code, not the line number, keeps an
entry matching while the lines around it move; change the line and the alert
is back, as on GitHub.

Exits with the number of results left, so a scan with any fails.
"""

import json
import os
import sys


def line_at(root, path, number):
    try:
        with open(os.path.join(root, path), encoding="utf-8", errors="replace") as f:
            for i, line in enumerate(f, 1):
                if i == number:
                    return line.strip()
    except OSError:
        pass
    return None


def main(sarif_path, dismissed_path, root):
    with open(sarif_path, encoding="utf-8") as f:
        results = json.load(f).get("runs", [{}])[0].get("results", [])
    with open(dismissed_path, encoding="utf-8") as f:
        dismissed = {(d["rule"], d["path"], d["code"].strip()) for d in json.load(f)}

    left, skipped = [], 0
    for r in results:
        loc = r["locations"][0]["physicalLocation"]
        path, number = loc["artifactLocation"]["uri"], loc["region"]["startLine"]
        if (r["ruleId"], path, line_at(root, path, number)) in dismissed:
            skipped += 1
            continue
        left.append(f"  {r['ruleId']} {path}:{number} - {r['message']['text']}")

    print("\n".join(left) if left else "  No issues found.")
    if skipped:
        print(f"  ({skipped} dismissed, listed in {os.path.basename(dismissed_path)})")
    return len(left)


if __name__ == "__main__":
    if len(sys.argv) != 4:
        sys.exit(__doc__)
    sys.exit(min(main(*sys.argv[1:]), 125))
