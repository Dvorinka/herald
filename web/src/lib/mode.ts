import { useSearchParams } from "react-router";

export type Mode = "live" | "test";

/** Live/Test traffic selection (ui.md section 1.3). URL state only: `?mode=test`. */
export function useMode(): Mode {
  const [params] = useSearchParams();
  return params.get("mode") === "test" ? "test" : "live";
}

/** Query suffix that carries test mode into a link, empty for live. */
export function modeSuffix(mode: Mode): string {
  return mode === "test" ? "?mode=test" : "";
}
