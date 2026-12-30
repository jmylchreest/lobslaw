import type { ReactNode } from "react";
import { Switch } from "../../components/ui";
import { SettingRow, type Status } from "../setting-row";

/** An on or off setting. */
export function Toggle({ label, hint, checked, onChange, status, children }: {
  label: string; hint?: string; checked: boolean; onChange: (checked: boolean) => void; status?: Status; children?: ReactNode;
}) {
  return <SettingRow label={label} hint={hint} status={status}
    control={props => <Switch {...props} checked={checked} onChange={onChange} />}>{children}</SettingRow>;
}
