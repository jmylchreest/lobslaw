import "./slider.css";

const STEPS = 1000;

/** Very wide ranges move by proportion, so small numbers stay reachable. */
export function scale(min: number, max: number) {
  const low = Math.max(min, 1), wide = max / low >= STEPS;
  const at = (value: number) => wide ? Math.round(STEPS * Math.log(Math.max(value, low) / low) / Math.log(max / low)) : value;
  return {
    min: wide ? 0 : min,
    max: wide ? STEPS : max,
    at,
    value(position: number, from: number) {
      if (!wide) return position;
      const next = Number((low * (max / low) ** (position / STEPS)).toPrecision(3));
      const whole = Math.min(max, Math.max(min, Math.round(next)));
      // Rounding must not pin an arrow key in place.
      return whole === from && position !== at(from) ? from + Math.sign(position - at(from)) : whole;
    },
  };
}

export function Slider({ label, value, valueText, min, max, onChange }: {
  label: string; value: number | undefined; valueText: string; min: number; max: number; onChange: (value: number) => void;
}) {
  const range = scale(min, max);
  return <input className="hb-slider" type="range" aria-label={label} aria-valuetext={valueText} min={range.min} max={range.max}
    value={value === undefined ? range.max : range.at(value)} onChange={e => onChange(range.value(Number(e.target.value), value ?? max))} />;
}
