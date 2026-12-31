import { useId, type ReactNode } from "react";
import { SaveStatus, type Status } from "./SaveStatus";
import "./setting-row.css";

export interface ControlProps { "aria-labelledby": string; "aria-describedby"?: string }

/** A name, a line about it, and its control at the end. */
export function SettingRow({ label, hint, status, statusId, control, children }: {
  label: ReactNode; hint?: ReactNode; status?: Status; statusId?: string; children?: ReactNode;
  control?: ReactNode | ((props: ControlProps) => ReactNode);
}) {
  const id = useId();
  const props = { "aria-labelledby": `${id}-label`, "aria-describedby": hint ? `${id}-hint` : undefined };
  return <div className="hb-setting-row">
    <div className="hb-setting-text">
      <p className="hb-setting-label" id={`${id}-label`}>{label}</p>
      {hint && <p className="hb-setting-hint" id={`${id}-hint`}>{hint}</p>}
    </div>
    {typeof control === "function" ? control(props) : control}
    {children && <div className="hb-setting-more">{children}</div>}
    {status !== undefined && <SaveStatus id={statusId} status={status} />}
  </div>;
}
