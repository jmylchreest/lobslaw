import { useId, type ReactNode } from "react";
import "./field.css";

export interface FieldProps { id: string; "aria-describedby"?: string; "aria-invalid"?: true }

/** A label, a hint and an error, tied to the control for screen readers. */
export function Field({ label, hint, error, children }: {
  label: string; hint?: string; error?: string; children: (props: FieldProps) => ReactNode;
}) {
  const id = useId();
  const described = [hint && `${id}-hint`, error && `${id}-error`].filter(Boolean).join(" ");
  return <div className="hb-field">
    <label htmlFor={id}>{label}</label>
    {children({ id, "aria-describedby": described || undefined, "aria-invalid": error ? true : undefined })}
    {hint && <p className="hb-field-hint" id={`${id}-hint`}>{hint}</p>}
    {error && <p className="hb-field-error" id={`${id}-error`}>{error}</p>}
  </div>;
}
