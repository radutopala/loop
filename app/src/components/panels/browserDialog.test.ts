import { describe, expect, it } from "vitest";
import { dialogButtons, dialogHeading, NO_DIALOGS, type PageDialog, withDialog, withoutDialog } from "./browserDialog";

const confirmOn = (target_id: string, message = "Delete it?"): PageDialog => ({ target_id, type: "confirm", message });

describe("withDialog / withoutDialog", () => {
  it("keeps one dialog per tab, the latest winning", () => {
    let d = withDialog(NO_DIALOGS, confirmOn("t1"));
    d = withDialog(d, confirmOn("t2"));
    d = withDialog(d, confirmOn("t1", "Really?"));
    expect([...d.keys()]).toEqual(["t1", "t2"]);
    expect(d.get("t1")?.message).toBe("Really?");
    expect(NO_DIALOGS.size).toBe(0);
  });

  it("keeps a target ID that names an object property as a plain key", () => {
    let d = withDialog(NO_DIALOGS, confirmOn("__proto__"));
    d = withDialog(d, confirmOn("constructor"));
    expect([...d.keys()]).toEqual(["__proto__", "constructor"]);
    expect(d.get("__proto__")?.target_id).toBe("__proto__");
    expect(withoutDialog(NO_DIALOGS, "toString")).toBe(NO_DIALOGS);
  });

  it("drops a tab's dialog and leaves the others", () => {
    const both = withDialog(withDialog(NO_DIALOGS, confirmOn("t1")), confirmOn("t2"));
    const d = withoutDialog(both, "t1");
    expect([...d.keys()]).toEqual(["t2"]);
    expect([...both.keys()]).toEqual(["t1", "t2"]);
  });

  it("returns the same map when the tab had no dialog, so state does not change", () => {
    const d = withDialog(NO_DIALOGS, confirmOn("t1"));
    expect(withoutDialog(d, "t9")).toBe(d);
  });
});

describe("dialogHeading / dialogButtons", () => {
  it.each<[string, string, { accept: string; dismiss: string }]>([
    ["confirm", "The page asks you to confirm:", { accept: "OK", dismiss: "Cancel" }],
    ["prompt", "The page asks:", { accept: "OK", dismiss: "Cancel" }],
    ["beforeunload", "Leave this page? Changes you made may not be saved.", { accept: "Leave", dismiss: "Stay" }],
  ])("%s", (type, heading, buttons) => {
    const d: PageDialog = { target_id: "t1", type, message: "m" };
    expect(dialogHeading(d)).toBe(heading);
    expect(dialogButtons(d)).toEqual(buttons);
  });
});
