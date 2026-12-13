import { useLayoutEffect, useRef, type RefObject } from "react";
import { toast } from "sonner";

import { t } from "./i18n";

/** Selection index after moving `dir` rows in a list of `count`, clamped. */
export function moveSel(sel: number, count: number, dir: 1 | -1) {
  if (count <= 0) return 0;
  return Math.min(count - 1, Math.max(0, sel + dir));
}

/** The row after (`dir` 1, older in a newest-first list) or before (`dir` -1)
 *  `current` in `ids`; null at either end or when `current` is absent. */
export function adjacentId(ids: readonly string[], current: string, dir: 1 | -1) {
  const i = ids.indexOf(current);
  if (i < 0) return null;
  return ids[i + dir] ?? null;
}

/** Single-letter shortcuts stay out of fields, dialogs and menus (ui.md 1.5). */
export function isTypingTarget(target: EventTarget | null) {
  return (
    target instanceof HTMLElement &&
    (target.isContentEditable || target.closest("input, textarea, select, [role='dialog'], [role='listbox'], [role='menu']") !== null)
  );
}

function copyText(value: string) {
  void navigator.clipboard
    .writeText(value)
    .then(() => toast.success(t("Copied"), { description: value }))
    .catch(() => toast.error(t("Not copied"), { description: t("The clipboard was unavailable.") }));
}

export interface ListKeys {
  sel: number;
  count: number;
  onSel: (sel: number) => void;
  onOpen?: () => void;
  onRefresh: () => void;
  searchRef?: RefObject<HTMLInputElement | null>;
  copyId?: string;
}

/** J/K move, Enter opens the selected row, `/` focuses the filter field when
 *  the list has one, R refreshes, C then I copies the selected row's id.
 *  Selection always indexes the rows actually shown, never held arrivals. */
export function useListKeys({ sel, count, onSel, onOpen, onRefresh, searchRef, copyId }: ListKeys) {
  const cAt = useRef(0);
  // Layout effect, not passive: the listener must exist before paint, or a
  // keypress typed right after navigating here is dropped (no handler yet).
  useLayoutEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || isTypingTarget(e.target)) return;
      const key = e.key.length === 1 ? e.key.toLowerCase() : e.key;
      if (key === "j") onSel(moveSel(sel, count, 1));
      else if (key === "k") onSel(moveSel(sel, count, -1));
      else if (e.key === "Enter") {
        if (onOpen && !(e.target instanceof HTMLButtonElement) && !(e.target instanceof HTMLAnchorElement)) onOpen();
      } else if (e.key === "/" && searchRef?.current) {
        e.preventDefault();
        searchRef.current.focus();
      } else if (key === "r") onRefresh();
      else if (key === "c") cAt.current = Date.now();
      else if (key === "i" && copyId && Date.now() - cAt.current < 1200) copyText(copyId);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [sel, count, onSel, onOpen, onRefresh, searchRef, copyId]);
}

export interface DetailKeys {
  id: string;
  ids: readonly string[];
  hasNextPage: boolean;
  fetchNextPage: () => Promise<{ ids: readonly string[]; hasNextPage: boolean }>;
  onBack: () => void;
  navigateTo: (id: string) => void;
}

/** `[` / `]` walk the newest-first list around the current item, fetching
 *  further pages until the item (or its neighbour past the loaded window)
 *  is found; Esc goes back to the list, C then I copies this item's id. */
export function useDetailKeys({ id, ids, hasNextPage, fetchNextPage, onBack, navigateTo }: DetailKeys) {
  const cAt = useRef(0);
  // Layout effect for the same reason as useListKeys: [/], Esc and C-then-I
  // typed immediately after opening the item must not be dropped.
  useLayoutEffect(() => {
    const go = async (dir: 1 | -1) => {
      let cur = ids;
      let more = hasNextPage;
      // shortcut: a deep-linked old item may sit many pages in; the list is the bound.
      // Fetch once even when `more` is false: the first page may still be loading.
      for (let page = 0; page < 200 && !cur.includes(id); page++) {
        const next = await fetchNextPage();
        cur = next.ids;
        more = next.hasNextPage;
        if (!more) break;
      }
      let target = adjacentId(cur, id, dir);
      if (!target && dir === 1 && more) {
        const next = await fetchNextPage();
        target = adjacentId(next.ids, id, dir);
      }
      if (target) navigateTo(target);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || isTypingTarget(e.target)) return;
      const key = e.key.length === 1 ? e.key.toLowerCase() : e.key;
      if (e.key === "[") void go(-1);
      else if (e.key === "]") void go(1);
      else if (e.key === "Escape") onBack();
      else if (key === "c") cAt.current = Date.now();
      else if (key === "i" && Date.now() - cAt.current < 1200) copyText(id);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [id, ids, hasNextPage, fetchNextPage, onBack, navigateTo]);
}
