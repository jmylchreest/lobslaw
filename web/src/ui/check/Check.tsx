import type { ReactNode } from "react";
import "./check.css";

/** A tick box and its words, as one target. */
export function Check({ checked, onChange, required, children }: { checked: boolean; onChange: (checked: boolean) => void; required?: boolean; children: ReactNode }) {
  return <label className="hb-tick">
    <input type="checkbox" required={required} checked={checked} onChange={e => onChange(e.target.checked)} />
    <span>{children}</span>
  </label>;
}
