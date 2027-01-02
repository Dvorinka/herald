import { createContext, useContext } from "react";

import type { StreamStatus } from "@/api/use-event-stream";

export interface ShellActions {
  openPalette: () => void;
  openSendTest: () => void;
  streamStatus: StreamStatus;
}

export const ShellContext = createContext<ShellActions>({
  openPalette: () => {},
  openSendTest: () => {},
  streamStatus: "offline",
});
export const useShell = () => useContext(ShellContext);
