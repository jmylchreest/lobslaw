import { createContext } from "react";
import type { Attached } from "../hearth/HobChat";

/** What pages can ask of the panel, where it fits. */
export const Beside = createContext<{
  ask: (bot: string, report: Attached) => void;
  putBack: (from: string, bot: string, report: Attached) => void;
} | undefined>(undefined);
