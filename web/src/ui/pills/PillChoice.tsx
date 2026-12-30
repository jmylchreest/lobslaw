import { useId } from "react";
import "./pills.css";

/** One of a few, as radio buttons under a legend. */
export function PillChoice<T extends string>({ label, hint, options, value, onChange }: {
  label: string; hint?: string; options: readonly { value: T; label: string }[]; value: T; onChange: (value: T) => void;
}) {
  const id = useId();
  return <fieldset className="hb-pill-choice" aria-describedby={hint && id}>
    <legend>{label}</legend>
    {hint && <p id={id}>{hint}</p>}
    <div className="hb-pills">
      {options.map(o => <label key={o.value}>
        <input type="radio" name={id} value={o.value} checked={o.value === value} onChange={() => onChange(o.value)} />
        {o.label}
      </label>)}
    </div>
  </fieldset>;
}
