import { useId, useState } from "react";
import type { ToolInfo } from "../api";
import { toolDisplayName } from "../toolNames";

export interface MSOption {
  value: string;
  /** Shown in the list. Falls back to the value. */
  label?: string;
  /** Secondary line: a tool's description, a bot's display name. */
  hint?: string;
  /** A badge beside the label, such as "Guide" for a prose skill. */
  tag?: string;
  /** A value that must also be chosen for this one to be usable. */
  requires?: string;
}

const proseRequirement = "skill_view";

/** Picker options for the tool catalogue; prose skills are badged and need skill_view. */
export function toolOptions(tools?: ToolInfo[] | null): MSOption[] {
  return (tools ?? []).map((t) => t.kind === "prose_skill"
    ? { value: t.name, label: t.name, hint: t.description, tag: "Guide", requires: proseRequirement }
    : { value: t.name, label: toolDisplayName(t.name), hint: t.description });
}

/** A searchable multi-select.
 *
 * Type to filter, Enter adds the first match, Backspace removes the
 * last chip. Hand-written rather than pulled in: the console ships no
 * component library, and a native <select multiple> cannot be searched,
 * which is the whole point when there are sixty tools.
 */
export function MultiSelect({ label, options, value, onChange, placeholder, hint, exclude, flagMissing }: {
  label: string;
  options: MSOption[];
  value: string[];
  onChange: (v: string[]) => void;
  placeholder?: string;
  hint?: string;
  /** Values offered elsewhere but not here — a bot cannot message itself. */
  exclude?: string[];
  /** Show chosen values absent from the options as unavailable; set once the options have loaded. */
  flagMissing?: boolean;
}) {
  const [q, setQ] = useState("");
  const [open, setOpen] = useState(false);
  const id = useId();

  const chosen = new Set(value);
  const banned = new Set(exclude ?? []);
  const pool = options.filter((o) => !banned.has(o.value));
  const byValue = new Map(pool.map((o) => [o.value, o]));
  const needle = q.trim().toLowerCase();
  const matches = needle === ""
    ? pool.filter((o) => !chosen.has(o.value))
    : pool.filter((o) => !chosen.has(o.value) &&
        (o.value.toLowerCase().includes(needle) ||
         (o.label ?? "").toLowerCase().includes(needle)));

  const missing = new Set(flagMissing ? value.filter((v) => !byValue.has(v) && !banned.has(v)) : []);
  const unmet = value.flatMap((v) => {
    const need = byValue.get(v)?.requires;
    return need && !chosen.has(need) ? [{ v, need }] : [];
  });

  function add(v: string) { onChange([...value, v]); setQ(""); }
  function remove(v: string) { onChange(value.filter((x) => x !== v)); }

  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>

      {value.length > 0 && (
        <div className="ms-chips">
          {value.map((v) => (
            <span key={v} className={`ms-chip${missing.has(v) ? " ms-missing" : ""}`}>
              {byValue.get(v)?.label ?? v}
              {byValue.get(v)?.tag && <small className="ms-tag">{byValue.get(v)?.tag}</small>}
              {missing.has(v) && <small className="ms-tag">Unavailable</small>}
              <button type="button" aria-label={`Remove ${byValue.get(v)?.label ?? v}`} onClick={() => remove(v)}>×</button>
            </span>
          ))}
        </div>
      )}

      <div className="ms">
        <input
          id={id}
          className="in"
          value={q}
          placeholder={placeholder ?? "Search…"}
          role="combobox"
          aria-expanded={open}
          aria-controls={`${id}-options`}
          aria-autocomplete="list"
          onChange={(e) => { setQ(e.target.value); setOpen(true); }}
          onFocus={() => setOpen(true)}
          onBlur={() => window.setTimeout(() => setOpen(false), 150)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && matches[0]) { e.preventDefault(); add(matches[0].value); }
            else if (e.key === "Escape") setOpen(false);
            else if (e.key === "Backspace" && q === "" && value.length) remove(value[value.length - 1]);
          }}
        />
        {open && (
          <div className="ms-menu" id={`${id}-options`} role="listbox" aria-label={label}>
            {matches.length === 0
              ? <div className="ms-none">{needle ? "No match" : "Nothing left to add"}</div>
              : matches.slice(0, 60).map((o) => (
                  <button
                    type="button"
                    key={o.value}
                    className="ms-item"
                    role="option"
                    aria-selected={false}
                    onMouseDown={(e) => e.preventDefault()}
                    onClick={() => add(o.value)}
                  >
                    <span className="ms-val">{o.label ?? o.value}{o.tag && <small className="ms-tag">{o.tag}</small>}</span>
                    {o.hint && <span className="ms-hint">{o.hint}</span>}
                  </button>
                ))}
          </div>
        )}
      </div>

      {unmet.length > 0 && (
        <div className="hint ms-warn" role="status">
          {unmet.map((u) => u.v).join(", ")} can only be read once {unmet[0].need} is named in this list.
        </div>
      )}
      {missing.size > 0 && (
        <div className="hint ms-warn" role="status">
          {[...missing].join(", ")} is not installed on this node. It stays on the list until you remove it.
        </div>
      )}
      {hint && <div className="hint">{hint}</div>}
    </div>
  );
}
