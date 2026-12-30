import "./slider.css";

const STEPS = 1000;

/** Very wide ranges move by proportion, so small numbers stay reachable. */
export function scale(min: number, max: number) {
  const low = Math.max(min, 1), wide = max / low >= STEPS;
  const at = (value: number) => wide ? Math.round(STEPS * Math.log(Math.max(value, low) / low) / Math.log(max / low)) : value;
  const value = (position: number) => {
    if (!wide) return position;
    // A logarithm can't reach zero; the far left means the minimum.
    if (position <= 0) return min;
    const next = Number((low * (max / low) ** (position / STEPS)).toPrecision(3));
    return Math.min(max, Math.max(min, Math.round(next)));
  };
  return {
    wide,
    min: wide ? 0 : min,
    max: wide ? STEPS : max,
    at,
    value,
    /** One arrow key press, which rounding must not pin in place. */
    step(from: number, by: 1 | -1) {
      const next = value(Math.min(STEPS, Math.max(0, at(from) + by)));
      return (next - from) * by > 0 ? next : Math.min(max, Math.max(min, from + by));
    },
  };
}

const arrows: Record<string, 1 | -1> = { ArrowRight: 1, ArrowUp: 1, ArrowLeft: -1, ArrowDown: -1 };

export function Slider({ label, value, valueText, min, max, onChange }: {
  label: string; value: number | undefined; valueText: string; min: number; max: number; onChange: (value: number) => void;
}) {
  const range = scale(min, max);
  const none = value === undefined;
  return <input className="hb-slider" type="range" aria-label={label} aria-valuetext={valueText} min={range.min} max={range.max}
    value={none ? range.max : range.at(value)} onChange={e => onChange(range.value(Number(e.target.value)))}
    // No value rests at the far right, where choosing the top changes nothing.
    onClick={e => { if (none) onChange(range.value(Number(e.currentTarget.value))); }}
    onKeyDown={e => {
      const by = arrows[e.key], top = none && (e.key === "End" || by === 1);
      if (!top && !(by && range.wide)) return;
      e.preventDefault();
      onChange(top ? max : range.step(value ?? max, by!));
    }} />;
}
