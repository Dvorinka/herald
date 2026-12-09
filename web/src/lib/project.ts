import { createContext, useContext } from "react";

export const ProjectContext = createContext<string | null>(null);

/** The project slug from the URL (/p/:project/...). */
export function useProject(): string {
  const p = useContext(ProjectContext);
  if (p === null) throw new Error("useProject outside a project route");
  return p;
}
