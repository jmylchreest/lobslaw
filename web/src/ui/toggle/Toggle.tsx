import { useLayoutEffect, useRef, type ReactNode, type RefObject } from "react";
import { Switch } from "../../components/ui";
import { moveFocus } from "../../lib/focus";
import { SettingRow, type Status } from "../setting-row";

/** Fields that go take focus with them, so the switch gets it. */
function Extras({ back, children }: { back: RefObject<HTMLButtonElement | null>; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const held = box.current!;
    return () => { if (held.contains(document.activeElement)) queueMicrotask(() => moveFocus(null, back.current)); };
  }, [back]);
  return <div ref={box} style={{ display: "contents" }}>{children}</div>;
}

/** An on or off setting. */
export function Toggle({ label, hint, checked, onChange, status, children }: {
  label: string; hint?: string; checked: boolean; onChange: (checked: boolean) => void; status?: Status; children?: ReactNode;
}) {
  const button = useRef<HTMLButtonElement>(null);
  return <SettingRow label={label} hint={hint} status={status}
    control={props => <Switch {...props} ref={button} checked={checked} onChange={onChange} />}>
    {children && <Extras back={button}>{children}</Extras>}
  </SettingRow>;
}
