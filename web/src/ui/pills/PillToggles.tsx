import { useId } from "react";
import "./pills.css";

/** Any number of a few, as pressed buttons; a fixed one is always on. */
export function PillToggles<T extends string>({ label, hint, fixed, options, selected, onToggle }: {
  label: string; hint?: string; fixed?: string; selected: readonly T[]; onToggle: (value: T) => void;
  options: readonly { value: T; label: string; name?: string }[];
}) {
  const id = useId();
  return <fieldset className="hb-pill-choice" aria-describedby={hint && id}>
    <legend>{label}</legend>
    {hint && <p id={id}>{hint}</p>}
    <div className="hb-pills">
      {fixed && <span className="hb-pill-fixed">{fixed}</span>}
      {options.map(o => <button type="button" key={o.value} aria-label={o.name} aria-pressed={selected.includes(o.value)} onClick={() => onToggle(o.value)}>
        {o.label}
      </button>)}
    </div>
  </fieldset>;
}
