import { useMemo, useState, type KeyboardEvent } from "react";
import { PushControls } from "../../components/PushControls";
import { useAsyncAction } from "../../components/ui";
import { useDesk } from "../../frame/DeskProvider";
import { timeZoneOrBrowser } from "../../hearth/timezone";
import { chime } from "../../lib/chime";
import { Button } from "../../ui/button";
import { Field } from "../../ui/field";
import { Section } from "../../ui/section";
import { SelectPill } from "../../ui/select-pill";
import { SettingRow, type ControlProps } from "../../ui/setting-row";
import { Toggle } from "../../ui/toggle";
import type { PrefPatch } from "./savePreferences";
import { usePreferences } from "./usePreferences";

const defaultQuietHours = { quietStart: "22:00", quietEnd: "07:00" };
type Typed = { key: "quietStart" | "quietEnd" | "timezone"; value: string; seen: PrefPatch };

export function ReachingYou() {
  const { state, user } = useDesk();
  const { prefs, saved, status, save } = usePreferences();
  // Typed fields save on leaving them, not on each keystroke.
  const [typed, setTyped] = useState<Typed>();
  const { run: runSound } = useAsyncAction();
  const quiet = !!(prefs.quietStart || prefs.quietEnd);
  const zone = timeZoneOrBrowser(prefs.timezone);
  // Older browsers (Safari before 15.4) can't list time zones; they keep the text field.
  const zones = useMemo(() => {
    if (typeof Intl.supportedValuesOf !== "function") return undefined;
    // The list leaves out UTC and aliases; adding only those keeps arrow keys steady.
    const listed = Intl.supportedValuesOf("timeZone");
    return [...new Set(["UTC", saved.timezone, zone].filter(z => z && !listed.includes(z))), ...listed].map(z => ({ value: z, label: z }));
  }, [saved.timezone, zone]);

  function typedProps(key: Typed["key"], group: "quiet" | "timezone") {
    const commit = () => {
      if (typed?.key !== key) return;
      setTyped(undefined);
      if (typed.value !== typed.seen[key]) save(group, { [key]: typed.value }, typed.seen);
    };
    return {
      value: typed?.key === key ? typed.value : prefs[key],
      onChange: (event: { target: { value: string } }) => setTyped({ key, value: event.target.value, seen: typed?.key === key ? typed.seen : prefs }),
      onBlur: commit,
      onKeyDown: (event: KeyboardEvent) => { if (event.key === "Enter") commit(); },
    };
  }

  const zoneControl = (ids: ControlProps) => zones
    ? <SelectPill label="Time zone" describedBy={ids["aria-describedby"]} options={zones} value={zone} onChange={timezone => save("timezone", { timezone })} />
    : <input required {...ids} {...typedProps("timezone", "timezone")} />;

  return <Section title="Reaching you">
    <SettingRow label="In the app" hint="Files stay in Files, and decisions wait on Home." control={<span>Always on</span>} />
    <SettingRow label="Push notifications" hint="Notify this device when a job needs attention."
      control={ids => state.demo ? <span>Sample</span> : <PushControls userId={user} labelledBy={ids["aria-labelledby"]} />} />
    <Toggle label="Quiet hours" hint="Hold browser alerts, delivery sounds and Telegram task notices while work continues." status={status.quiet ?? {}}
      checked={quiet} onChange={on => { setTyped(undefined); save("quiet", on ? defaultQuietHours : { quietStart: "", quietEnd: "" }); }}>
      {quiet && <>
        <Field label="Quiet from">{field => <input type="time" {...field} {...typedProps("quietStart", "quiet")} />}</Field>
        <Field label="Quiet until">{field => <input type="time" {...field} {...typedProps("quietEnd", "quiet")} />}</Field>
      </>}
    </Toggle>
    <SettingRow label="Time zone" hint="Schedules and quiet hours follow this zone." status={status.timezone ?? {}} control={zoneControl}>
      {!saved.timezone && <>
        <span>Not saved yet. This is your browser’s zone.</span>
        <Button onClick={() => save("timezone", { timezone: zone })}>Use this zone</Button>
      </>}
    </SettingRow>
    <Toggle label="Delivery sound" hint="Play a soft sound for new deliveries." status={status.sound ?? {}}
      checked={prefs.sound} onChange={sound => save("sound", { sound })}>
      <Button onClick={() => runSound(chime)}>Play sample sound</Button>
    </Toggle>
  </Section>;
}
