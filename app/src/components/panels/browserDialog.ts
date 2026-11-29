/**
 * A JavaScript dialog blocking a tab. Headless Chrome never shows one — the
 * page just stops until it is answered — so the pane shows it instead.
 * Alerts never get here: the backend accepts them on its own.
 */
export interface PageDialog {
  target_id: string;
  type: string; // "confirm", "prompt" or "beforeunload"
  message: string;
  default_prompt?: string;
  url?: string;
}

/**
 * The dialog each tab is blocked on, by target ID. A Map, not an object: a
 * target ID read off the wire is only ever a key, so one such as
 * "__proto__" or "constructor" can't reach or shadow an object's own
 * properties.
 */
export type PageDialogs = ReadonlyMap<string, PageDialog>;

export const NO_DIALOGS: PageDialogs = new Map();

export function withDialog(dialogs: PageDialogs, d: PageDialog): PageDialogs {
  return new Map(dialogs).set(d.target_id, d);
}

/** Drops targetId's dialog; returns dialogs itself when it had none. */
export function withoutDialog(dialogs: PageDialogs, targetId: string): PageDialogs {
  if (!dialogs.has(targetId)) return dialogs;
  const rest = new Map(dialogs);
  rest.delete(targetId);
  return rest;
}

/** What the bar says above the page's own message. */
export function dialogHeading(d: PageDialog): string {
  switch (d.type) {
    case "prompt":
      return "The page asks:";
    case "beforeunload":
      return "Leave this page? Changes you made may not be saved.";
    default:
      return "The page asks you to confirm:";
  }
}

/** The labels on the accept and dismiss buttons. */
export function dialogButtons(d: PageDialog): { accept: string; dismiss: string } {
  return d.type === "beforeunload" ? { accept: "Leave", dismiss: "Stay" } : { accept: "OK", dismiss: "Cancel" };
}
