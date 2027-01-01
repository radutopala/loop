import type { TimelineItem } from "../../types";

export type ToolResult = { text: string; is_error: boolean; truncated: boolean; images?: string[] };

/** pairToolResults pairs each tool_use with its tool_result by
 *  tool_use_id, so the two render as one pill with its output: the results
 *  by tool_use_id, and the ids whose tool_use is there to show its result
 *  (the tool_result rows of those are skipped). Items without a
 *  tool_use_id (live events without a stable id) aren't paired. */
export function pairToolResults(items: TimelineItem[]): { resultsByToolUseID: Map<string, ToolResult>; skippedToolResultIDs: Set<string> } {
  const results = new Map<string, ToolResult>();
  for (const it of items) {
    if (it.kind === "tool_result" && it.tool_use_id) {
      results.set(it.tool_use_id, { text: it.text, is_error: it.is_error ?? false, truncated: it.truncated ?? false, images: it.images });
    }
  }
  const skipped = new Set<string>();
  for (const it of items) {
    if (it.kind === "tool_use" && it.tool_use_id && results.has(it.tool_use_id)) skipped.add(it.tool_use_id);
  }
  return { resultsByToolUseID: results, skippedToolResultIDs: skipped };
}
