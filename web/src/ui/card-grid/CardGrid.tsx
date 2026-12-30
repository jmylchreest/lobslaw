import { Children, type ReactNode } from "react";
import "./card-grid.css";

/** Cards in columns on wide screens, a list on phones. */
export function CardGrid({ children }: { children: ReactNode }) {
  return <ul className="hb-card-grid">{Children.map(children, child => <li>{child}</li>)}</ul>;
}
