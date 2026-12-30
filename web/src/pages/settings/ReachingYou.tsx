import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { PushControls } from "../../components/PushControls";
import { useAsyncAction } from "../../components/ui";
import { useDesk } from "../../frame/DeskProvider";
import { timeZoneOrBrowser } from "../../hearth/timezone";
import { chime } from "../../lib/chime";
import { Button } from "../../ui/button";
import { Field } from "../../ui/field";
import { Section } from "../../ui/section";
import { SelectPill } from "../../ui/select-pill";
import { Extras, SettingRow, type ControlProps } from "../../ui/setting-row";
import { Toggle } from "../../ui/toggle";
import { finished, quietProblem, type Typed } from "./typed";
import { usePreferences } from "./usePreferences";

const defaultQuietHours = { quietStart: "22:00", quietEnd: "07:00" };

export function ReachingYou() {
  const { state, user } = useDesk();
  const { prefs, saved, status, save } = usePreferences();
  // Typed fields save on leaving them, not on each keystroke.
  const [typed, setTyped] = useState<Typed>({});
  const [held, setHeld] = useState("");
  const quietNote = useId();
  const { run: runSound } = useAsyncAction();
  const quiet = !!(prefs.quietStart || prefs.quietEnd);
  const zone = timeZoneOrBrowser(prefs.timezone);
  const zoneList = useRef<HTMLSelectElement & HTMLInputElement>(null);
  // Older browsers (Safari before 15.4) can't list time zones; they keep the text field.
  const zones = useMemo(() => {
    if (typeof Intl.supportedValuesOf !== "function") return undefined;
    // The list leaves out UTC and aliases; adding only those keeps arrow keys steady.
    const listed = Intl.supportedValuesOf("timeZone");
    return [...new Set(["UTC", saved.timezone, zone].filter(z => z && !listed.includes(z))), ...listed].map(z => ({ value: z, label: z }));
  }, [saved.timezone, zone]);

  function commit(keys: readonly (keyof Typed)[]) {
    if (!keys.some(key => typed[key] !== undefined)) return;
    const patch = finished(keys, typed, prefs);
    if (keys.includes("quietStart")) setHeld(patch ? "" : quietProblem({ ...prefs, ...typed }));
    if (!patch) return;
    setTyped(now => Object.fromEntries(Object.entries(now).filter(([key]) => !keys.includes(key as keyof Typed))));
    if (keys.some(key => patch[key] !== undefined && patch[key] !== prefs[key])) save(keys[0] === "timezone" ? "timezone" : "quiet", patch);
  }

  // A finished value is saved when the page goes, as with Back.
  const leaving = useRef(() => {});
  leaving.current = () => { commit(["quietStart", "quietEnd"]); commit(["timezone"]); };
  useEffect(() => () => leaving.current(), []);

  function typedProps(key: keyof Typed) {
    const keys = key === "timezone" ? ["timezone"] as const : ["quietStart", "quietEnd"] as const;
    return {
      value: typed[key] ?? prefs[key],
      onChange: (event: { target: { value: string } }) => setTyped(now => ({ ...now, [key]: event.target.value })),
      onBlur: () => commit(keys),
      onKeyDown: (event: KeyboardEvent) => {
        if (event.key !== "Enter") return;
        // Otherwise the same press reaches the switch focus moves to.
        event.preventDefault();
        commit(keys);
      },
    };
  }

  const heldProps = { "aria-invalid": !!held || undefined, "aria-describedby": held ? quietNote : undefined };

  function takeZone() {
    save("timezone", { timezone: zone });
    // The button goes once the zone is saved.
    zoneList.current?.focus();
  }

  const zoneControl = (ids: ControlProps) => zones
    ? <SelectPill ref={zoneList} label="Time zone" describedBy={ids["aria-describedby"]} options={zones} value={zone} onChange={timezone => save("timezone", { timezone })} />
    : <input ref={zoneList} required {...ids} {...typedProps("timezone")} />;

  return <Section title="Reaching you">
    <SettingRow label="In the app" hint="Files stay in Files, and decisions wait on Home." control={<span>Always on</span>} />
    <SettingRow label="Push notifications" hint="Notify this device when a job needs attention."
      control={ids => state.demo ? <span>Sample</span> : <PushControls userId={user} labelledBy={ids["aria-labelledby"]} />} />
    <Toggle label="Quiet hours" hint="Hold browser alerts, delivery sounds and Telegram task notices while work continues."
      status={held && quiet ? { error: held } : status.quiet ?? {}} statusId={quietNote} checked={quiet}
      onChange={on => { setTyped({}); setHeld(""); save("quiet", on ? defaultQuietHours : { quietStart: "", quietEnd: "" }); }}>
      {quiet && <>
        <Field label="Quiet from">{field => <input type="time" {...field} {...heldProps} {...typedProps("quietStart")} />}</Field>
        <Field label="Quiet until">{field => <input type="time" {...field} {...heldProps} {...typedProps("quietEnd")} />}</Field>
      </>}
    </Toggle>
    <SettingRow label="Time zone" hint="Schedules and quiet hours follow this zone." status={status.timezone ?? {}} control={zoneControl}>
      {!saved.timezone && <Extras back={zoneList}>
        <span>Not saved yet. This is your browser’s zone.</span>
        <Button onClick={takeZone}>Use this zone</Button>
      </Extras>}
    </SettingRow>
    <Toggle label="Delivery sound" hint="Play a soft sound for new deliveries." status={status.sound ?? {}}
      checked={prefs.sound} onChange={sound => save("sound", { sound })}>
      <Button onClick={() => runSound(chime)}>Play sample sound</Button>
    </Toggle>
  </Section>;
}
