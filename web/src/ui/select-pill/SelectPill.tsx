import { Icon } from "../../hearth/Icon";
import "./select-pill.css";

export function SelectPill<T extends string>({ label, options, value, onChange }: {
  label: string; options: readonly { value: T; label: string }[]; value: T; onChange: (value: T) => void;
}) {
  return <span className="hb-select-pill">
    <select aria-label={label} value={value} onChange={e => onChange(e.target.value as T)}>
      {options.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
    </select>
    <Icon name="chevron" size={14} />
  </span>;
}
