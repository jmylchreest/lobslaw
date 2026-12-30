import type { Ref } from "react";
import { Icon, type IconName } from "../../hearth/Icon";
import "./select-pill.css";

export function SelectPill<T extends string>({ label, options, value, onChange, icon, ref, describedBy }: {
  label: string; options: readonly { value: T; label: string }[]; value: T; onChange: (value: T) => void;
  icon?: IconName; ref?: Ref<HTMLSelectElement>; describedBy?: string;
}) {
  return <span className={icon ? "hb-select-pill with-icon" : "hb-select-pill"}>
    {icon && <Icon name={icon} size={16} />}
    <select ref={ref} aria-label={label} aria-describedby={describedBy} value={value} onChange={e => onChange(e.target.value as T)}>
      {options.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
    </select>
    <Icon name="chevron" size={14} />
  </span>;
}
