import { Icon } from "../../hearth/Icon";
import "./search-field.css";

export function SearchField({ label, placeholder, value, onChange }: {
  label: string; placeholder: string; value: string; onChange: (value: string) => void;
}) {
  return <span className="hb-search-field">
    <Icon name="search" size={16} />
    <input type="search" aria-label={label} placeholder={placeholder} value={value} onChange={e => onChange(e.target.value)} />
  </span>;
}
