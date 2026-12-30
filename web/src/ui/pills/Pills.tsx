import "./pills.css";

export interface Pill<T extends string> { value: T; label: string; count?: number }

export function Pills<T extends string>({ label, options, value, onChange }: {
  label: string; options: readonly Pill<T>[]; value: T; onChange: (value: T) => void;
}) {
  return <div className="hb-pills" role="group" aria-label={label}>
    {options.map(o => <button type="button" key={o.value} aria-pressed={o.value === value} onClick={() => onChange(o.value)}>
      {o.label}{!!o.count && ` ${o.count}`}
    </button>)}
  </div>;
}
