import type { ReactNode } from "react";
import "./empty-note.css";

export function EmptyNote({ children }: { children: ReactNode }) {
  return <p className="hb-empty-note">{children}</p>;
}
