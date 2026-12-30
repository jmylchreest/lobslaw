import { createContext } from "react";
import type { ReportReference } from "../api";

/** What pages can ask of the chat panel, where it fits. */
export const Beside = createContext<{
  ask: (bot: string, report: ReportReference) => void;
  putBack: (from: string, bot: string) => void;
} | undefined>(undefined);
