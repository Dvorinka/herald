import { createContext, useContext } from "react";

export interface ShellActions {
  openPalette: () => void;
  openSendTest: () => void;
}

export const ShellContext = createContext<ShellActions>({ openPalette: () => {}, openSendTest: () => {} });
export const useShell = () => useContext(ShellContext);
