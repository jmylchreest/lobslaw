import { useScenerySettings } from "../../features/scenery";
import { themePreferences, useHearthTheme, type ThemePreference } from "../../hearth/hearthTheme";
import { PillChoice } from "../../ui/pills";
import { Section } from "../../ui/section";
import { Toggle } from "../../ui/toggle";

const themeLabels: Record<ThemePreference, string> = { system: "System", light: "Light", dark: "Dark" };

export function ViewOutside() {
  const theme = useHearthTheme(), scenery = useScenerySettings();
  return <Section title="The view outside">
    <PillChoice label="Appearance" hint="System follows this device. Saved in this browser." value={theme.preference} onChange={theme.setPreference}
      options={themePreferences.map(value => ({ value, label: themeLabels[value] }))} />
    <Toggle label="Follow my time of day" hint="Rough sunrise and sunset for your time zone." checked={scenery.followClock} onChange={scenery.setFollowClock} />
    <Toggle label="Let the house move" hint="Smoke, windows, trees and clouds." checked={scenery.moving} onChange={scenery.setMoving} />
  </Section>;
}
