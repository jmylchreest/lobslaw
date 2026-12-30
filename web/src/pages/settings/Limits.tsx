import { Link } from "react-router-dom";
import { LimitSetting, useNodeSettings } from "../../features/node-settings";
import { useDesk } from "../../frame/DeskProvider";
import { Button } from "../../ui/button";
import { Notice } from "../../ui/notice";
import { Section } from "../../ui/section";

export function Limits() {
  const { state } = useDesk();
  const { view, error, reload } = useNodeSettings();
  return <Section title="How hard they work">
    <p>Changes apply to turns that start after you save, on every node, with no restart. A saved value overrides config.toml.</p>
    {view && !view.can_write && <p>You can see these limits but not change them. Only an operator can.</p>}
    {error && state.demo && <p>Available in a live workshop</p>}
    {error && !state.demo && <Notice action={<Button onClick={() => void reload()}>Retry</Button>}>{error}</Notice>}
    {!view && !error && <p>Loading limits…</p>}
    {view?.settings.filter(row => row.tier === 1).map(row => <LimitSetting key={row.key} row={row} revision={view.revision} onChanged={reload} />)}
    <p><Link to="/settings/system">System settings →</Link></p>
  </Section>;
}
