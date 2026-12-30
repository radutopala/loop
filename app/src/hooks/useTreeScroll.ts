import { type RefObject, useEffect, useLayoutEffect, useRef } from "react";
import { storageGetJSON, storageSetJSON } from "../utils/storage";

// How far each channel's file tree is scrolled, so it's as left when the
// channel shows again.
export const TREE_SCROLL_KEY = "loop-file-tree-scroll";
const SAVE_DELAY_MS = 200;

function loadTreeScroll(channelId: string): number {
  const top = storageGetJSON<Record<string, unknown>>(TREE_SCROLL_KEY)?.[channelId];
  return typeof top === "number" ? top : 0;
}

function saveTreeScroll(channelId: string, top: number) {
  const all = storageGetJSON<Record<string, number>>(TREE_SCROLL_KEY) ?? {};
  if (top > 0) all[channelId] = top;
  else delete all[channelId];
  storageSetJSON(TREE_SCROLL_KEY, all);
}

interface TreeScrollOptions {
  /** Whether the folders open at the start are all listed. */
  loaded: boolean;
  /** Whether search results show in the tree's place. */
  listing: boolean;
  /** The tree row to have in view once the tree is back in place. */
  keepInView: () => Element | null | undefined;
}

/**
 * Keeps a channel's file tree scrolled where it was: when the channel shows
 * again, and when a search closes. Folders list one by one and push the rows
 * below them down, so the position is set again until they all have, or until
 * the user takes over. Returns whether the tree is still being put back.
 */
export function useTreeScroll(ref: RefObject<HTMLElement | null>, channelId: string, { loaded, listing, keepInView }: TreeScrollOptions): () => boolean {
  const topRef = useRef(0);
  const restoringRef = useRef(false);
  const listingRef = useRef(listing);
  listingRef.current = listing;

  useLayoutEffect(() => {
    // The ref's element shows for as long as the panel does.
    const el = ref.current as HTMLElement;
    let saved = loadTreeScroll(channelId);
    topRef.current = saved;
    restoringRef.current = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const save = () => {
      clearTimeout(timer);
      if (topRef.current === saved) return;
      saved = topRef.current;
      saveTreeScroll(channelId, saved);
    };
    const onScroll = () => {
      if (restoringRef.current || listingRef.current) return;
      topRef.current = el.scrollTop;
      clearTimeout(timer);
      timer = setTimeout(save, SAVE_DELAY_MS);
    };
    const takeOver = () => {
      if (!listingRef.current) restoringRef.current = false;
    };
    el.addEventListener("scroll", onScroll);
    for (const type of ["wheel", "pointerdown", "keydown"]) el.addEventListener(type, takeOver, { passive: true });
    return () => {
      save();
      el.removeEventListener("scroll", onScroll);
      for (const type of ["wheel", "pointerdown", "keydown"]) el.removeEventListener(type, takeOver);
    };
  }, [ref, channelId]);

  useEffect(() => {
    if (listing) restoringRef.current = true;
  }, [listing]);

  useLayoutEffect(() => {
    if (!restoringRef.current || listing) return;
    (ref.current as HTMLElement).scrollTop = topRef.current;
    if (!loaded) return;
    restoringRef.current = false;
    keepInView()?.scrollIntoView({ block: "nearest" });
  });

  return () => restoringRef.current;
}
