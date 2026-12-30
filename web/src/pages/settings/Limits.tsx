import { LimitSetting, useNodeSettings } from "../../features/node-settings";
import { useDesk } from "../../frame/DeskProvider";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Notice } from "../../ui/notice";
import { Section } from "../../ui/section";

export function Limits() {
  const { state, setMessage } = useDesk();
  const { view, error, retry, landing, save } = useNodeSettings();
  return <Section ref={landing} title="How hard they work">
    <p>Changes apply to turns that start after you save, on every node, with no restart. A saved value overrides config.toml.</p>
    {view && !view.can_write && <p>You can see these limits but not change them. Only an operator can.</p>}
    {error && state.demo && <p>Available in a live workshop</p>}
    {error && !state.demo && <Notice action={<Button onClick={retry}>Retry</Button>}>{error}</Notice>}
    {!view && !error && <p>Loading limits…</p>}
    {view?.settings.filter(row => row.tier === 1).map(row => <LimitSetting key={row.key} row={row} save={save} onLost={setMessage} />)}
    <p><ButtonLink to="/settings/system" icon="arrow">System settings</ButtonLink></p>
  </Section>;
}
