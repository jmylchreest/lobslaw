import "./meter.css";

/** A figure against its limit, with a bar where there is one. */
export function Meter({ label, text, value, max }: { label: string; text: string; value: number; max?: number }) {
  return <div className="hb-meter">
    <p><span>{label}</span><span>{text}</span></p>
    {!!max && max > 0 && <progress aria-label={label} aria-valuetext={text} value={Math.min(value, max)} max={max} />}
  </div>;
}
