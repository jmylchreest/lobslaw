import { useRef, type ReactNode } from "react";
import { Switch } from "../../components/ui";
import { Extras, SettingRow, type Status } from "../setting-row";

/** An on or off setting. */
export function Toggle({ label, hint, checked, onChange, status, statusId, children }: {
  label: string; hint?: string; checked: boolean; onChange: (checked: boolean) => void; status?: Status; statusId?: string; children?: ReactNode;
}) {
  const button = useRef<HTMLButtonElement>(null);
  return <SettingRow label={label} hint={hint} status={status} statusId={statusId}
    control={props => <Switch {...props} ref={button} checked={checked} onChange={onChange} />}>
    {children && <Extras back={button}>{children}</Extras>}
  </SettingRow>;
}
