import { createContext } from "react";
import type { Attached } from "../hearth/HobChat";

/** What pages can ask of the chat panel. */
export const Beside = createContext<{
  /** Missing where the panel does not fit. */
  room?: {
    ask: (bot: string, report: Attached) => void;
    putBack: (from: string, bot: string, report: Attached) => void;
  };
  detach: () => void;
}>({ detach: () => {} });
