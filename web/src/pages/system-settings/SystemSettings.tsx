import { FileSettings, useNodeSettings } from "../../features/node-settings";
import { PanelPage } from "../../templates/panel-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Notice } from "../../ui/notice";
import { Section } from "../../ui/section";

export function SystemSettings() {
  const { view, error, retry, landing } = useNodeSettings();
  const file = view?.settings.filter(row => row.tier !== 1) ?? [];
  return <PanelPage title="System settings" intro="The settings that live in config.toml. Limits you can change without a restart are on Settings."
    actions={<ButtonLink to="/settings/delivery">Back to Settings</ButtonLink>}
    empty={!view && !error && "Loading settings…"}>
    {error && <Notice action={<Button onClick={retry}>Retry</Button>}>{error}</Notice>}
    {view && <Section ref={landing} title="Restart needed (config.toml)">
      <p>These are changed in config.toml, and the node must restart to pick them up.{view.can_write ? " Copy the line to paste into the file." : ""}</p>
      <FileSettings rows={file} writer={view.can_write} />
    </Section>}
  </PanelPage>;
}
