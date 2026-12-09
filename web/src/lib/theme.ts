import { useCallback, useSyncExternalStore } from "react";

export type ThemePref = "light" | "dark" | "system";
export type Theme = "light" | "dark";

const KEY = "herald.theme";
const media = () => window.matchMedia("(prefers-color-scheme: dark)");

// ponytail: the preference lives in localStorage per browser; system.md wants it
// per user through the API once /v1/me can store settings.
function readPref(): ThemePref {
  try {
    const v = localStorage.getItem(KEY);
    if (v === "light" || v === "dark") return v;
  } catch {
    // storage blocked: fall through to the OS preference
  }
  return "system";
}

function resolve(pref: ThemePref): Theme {
  if (pref === "system") return media().matches ? "dark" : "light";
  return pref;
}

const listeners = new Set<() => void>();
function emit() {
  document.documentElement.setAttribute("data-theme", resolve(readPref()));
  listeners.forEach((l) => l());
}

function subscribe(l: () => void) {
  listeners.add(l);
  const m = media();
  m.addEventListener("change", emit);
  return () => {
    listeners.delete(l);
    m.removeEventListener("change", emit);
  };
}

// public/theme.js sets data-theme before first paint (and honours ?theme=);
// the attribute is the source of truth for what is on screen.
const snapshot = (): Theme =>
  document.documentElement.getAttribute("data-theme") === "dark" ? "dark" : "light";

export function useTheme() {
  const resolved = useSyncExternalStore(subscribe, snapshot, () => "light" as const);
  const setPref = useCallback((pref: ThemePref) => {
    try {
      if (pref === "system") localStorage.removeItem(KEY);
      else localStorage.setItem(KEY, pref);
    } catch {
      // storage blocked: the change still applies to this page
      document.documentElement.setAttribute("data-theme", resolve(pref));
      listeners.forEach((l) => l());
      return;
    }
    emit();
  }, []);
  const toggle = useCallback(() => setPref(resolved === "dark" ? "light" : "dark"), [resolved, setPref]);
  return { resolved, setPref, toggle };
}
