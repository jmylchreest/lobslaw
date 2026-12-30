import type { Bot, Group } from "../api";
import { HobPortrait as Portrait } from "./HobPortrait";
import type { JobInput, Snapshot } from "./model";
import { botName, hobRole } from "./presentation";

/** Who takes a job: the chosen hob or the lead, with that hob's workshop and standing notes. */
export function jobTaker(bots: Bot[], bot: string, team: Group | undefined, notes: Snapshot["notes"]): Pick<JobInput, "bot" | "team" | "context"> {
  const hobs = bots.filter((b) => b.enabled);
  const choice = bot || (hobs.find((b) => b.is_coordinator) || hobs[0])?.id || "";
  return { bot: choice, team: team?.id || bots.find((b) => b.id === choice)?.group_id || "", context: notes?.[choice] || "" };
}

/** The hobs on duty as radio cards, with Auto leaving it to the lead. */
export function HobPicker({ bots, value, onChange }: { bots: Bot[]; value: string; onChange: (id: string) => void }) {
  const hobs = bots.filter((b) => b.enabled);
  const lead = jobTaker(bots, "", undefined, null).bot;
  return (
    <fieldset className="hb-sb-field hb-sb-hobs">
      <legend>Who takes it</legend>
      <label className="hb-sb-hob">
        <input type="radio" name="hob" value="" checked={!value} onChange={() => onChange("")} />
        <span className="hb-sb-hob-art" aria-hidden="true">A</span>
        <span>
          <strong>Auto</strong>
          <small>{lead ? `${botName(bots, lead)} picks` : "No hob is on duty"}</small>
        </span>
      </label>
      {hobs.map((b) => (
        <label className="hb-sb-hob" key={b.id}>
          <input type="radio" name="hob" value={b.id} checked={value === b.id} onChange={() => onChange(b.id)} />
          <Portrait bot={b.id} size={28} />
          <span>
            <strong>{b.display_name || b.id}</strong>
            <small>{hobRole(b)}</small>
          </span>
        </label>
      ))}
    </fieldset>
  );
}
