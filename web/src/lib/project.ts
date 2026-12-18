import { createContext, useContext } from "react";

export const ProjectContext = createContext<string | null>(null);

/** The project slug from the URL (/p/:project/...). */
export function useProject(): string {
  const p = useContext(ProjectContext);
  if (p === null) throw new Error("useProject outside a project route");
  return p;
}

/** The API slug rule (mirrors internal/api projectSlugShape). */
export const PROJECT_SLUG_SHAPE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

export function projectSlugValid(slug: string): boolean {
  return PROJECT_SLUG_SHAPE.test(slug);
}

/** Derives a slug from a display name: accents stripped, lowercase, runs of
 *  non-alphanumerics collapsed to one hyphen, edges trimmed, capped at the
 *  API's 63 characters. May return "" (name had no letters or digits). */
export function slugifyProjectName(name: string): string {
  const flat = name
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase();
  return flat
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 63)
    .replace(/-+$/g, "");
}
