import { useEffect, useId, useRef, useState, useSyncExternalStore, type MouseEvent } from "react";
import { useNavigate } from "react-router-dom";
import { api, type Bot, type Group } from "../../api";
import { useFeedback } from "../../components/Motion";
import { useLoad } from "../../components/ui";
import { workshopCapacity } from "../../hearth/HobPortrait";
import { hobStarters } from "../../hearth/hobStarters";
import { moveFocus } from "../../lib/focus";
import type { Kept } from "../../lib/kept";
import { addHob, hobId, sameHob, type AddState, type HobDraft, type NewHob } from "../../lib/newHob";
import { toolDisplayName } from "../../toolNames";
import { Button } from "../../ui/button";
import { Field } from "../../ui/field";
import { Notice } from "../../ui/notice";
import { painting } from "../hob-art/paintings";
import "./add-hob.css";

type Starter = (typeof hobStarters)[number];
// The painting beside each starter, in their listed order.
const ART = [3, 0, 2, 4, 1, 7];
const OWN = "own";

const without = <T,>(all: Record<string, T>, key: string) => Object.fromEntries(Object.entries(all).filter(([name]) => name !== key));

const blank: HobDraft = { id: "", display_name: "", description: "", instructions: "" };
const draftOf = (starter?: Starter): HobDraft => starter
  ? { id: hobId(starter.name), display_name: starter.name, description: starter.job, instructions: starter.brief }
  : blank;

/** "Search the web" and two more read as one sentence. */
function sentence(names: readonly string[]) {
  const words = names.map(name => name[0].toLowerCase() + name.slice(1));
  const list = words.length > 1 ? `${words.slice(0, -1).join(", ")} and ${words.at(-1)}` : words[0];
  return `${list[0].toUpperCase()}${list.slice(1)}.`;
}

/** A card for each starter and a panel to welcome the chosen one in. */
export function AddHob({ team, hobs, asked, kept, reload, arrive, say }: {
  team?: Group; hobs: readonly Bot[]; asked?: string | null; kept: Kept<AddState>;
  reload: () => Promise<void>; arrive: (bot: Bot) => void; say: (message: string) => void;
}) {
  // An address that names a starter chooses it.
  useState(() => {
    const named = hobStarters.find(s => s.name === asked)?.name;
    if (named) kept.set(state => ({ ...state, choice: named }));
  });
  const { choice = hobStarters[0].name, drafts, refusals, sent, sending, arrived } = useSyncExternalStore(kept.subscribe, kept.get, kept.get);
  const [roleOpen, setRoleOpen] = useState(false);
  const live = useRef(true);
  const cards = useRef<HTMLDivElement>(null), heading = useRef<HTMLHeadingElement>(null);
  const navigate = useNavigate();
  const notify = useFeedback();
  const tools = useLoad(api.tools);
  const reasonId = useId(), headingId = useId();
  useEffect(() => { live.current = true; return () => { live.current = false; }; }, []);

  const starter = hobStarters.find(s => s.name === choice);
  const draft = drafts[choice] ?? draftOf(starter);
  const available = starter?.tools.filter(name => tools.data?.some(tool => tool.name === name)) ?? [];
  const missing = starter?.tools.filter(name => !available.includes(name)) ?? [];
  const full = (team?.bots ?? 0) >= workshopCapacity;
  const taken = sent?.hob.id !== draft.id && hobs.some(bot => bot.id === draft.id);
  const name = draft.display_name.trim() || draft.id;
  const unsure = sent?.state === "unsure" ? sent.hob.display_name : undefined;
  const busy = !!sending, refusal = refusals[choice];
  const reason = full ? "There is no room until a hob is moved or removed."
    : starter && !tools.data ? tools.error ? "The tools could not be listed, so this one cannot start yet." : "Checking which tools are here."
    : starter && !available.length ? "Connect one of its tools first."
    : !draft.id ? draft.display_name.trim() ? "Give it an ID." : "Give your hob a name."
    : !draft.instructions.trim() ? "Write its instructions."
    : taken ? "Change the name or the ID." : "";

  function change(next: Partial<HobDraft>) {
    const changed = { ...draft, ...next };
    // A name with no usable letters leaves the ID to be typed.
    if (next.display_name?.trim() && !changed.id) setRoleOpen(true);
    kept.set(state => ({ ...state, arrived: undefined, drafts: { ...state.drafts, [choice]: changed }, refusals: without(state.refusals, choice) }));
  }
  function pick(next: string, event: MouseEvent<HTMLButtonElement>) {
    setRoleOpen(false);
    kept.set(state => ({ ...state, choice: next }));
    // Stacked under the cards, the panel is out of sight.
    const panel = heading.current?.parentElement, list = cards.current;
    if (panel && list && panel.getBoundingClientRect().top >= list.getBoundingClientRect().bottom) {
      moveFocus(event.currentTarget, heading.current, {});
      panel.scrollIntoView({ block: "nearest" });
    }
  }

  async function welcome() {
    if (kept.get().sending || (reason && !unsure)) return;
    const hob: NewHob = {
      group_id: team?.id, id: draft.id.trim(), display_name: draft.display_name.trim() || draft.id.trim(),
      description: draft.description.trim(), instructions: draft.instructions.trim(),
      ...(starter ? { tools: available } : {}),
    };
    const earlier = sent;
    kept.set(state => ({ ...state, sending: true, arrived: undefined, refusals: without(state.refusals, choice) }));
    const added = await addHob(hob, earlier);
    // Told where they are now, if the card or page has gone.
    const elsewhere = () => !live.current || (kept.get().choice ?? hobStarters[0].name) !== choice;
    if (added.kind === "refused") {
      kept.set(state => ({ ...state, sending: false, sent: undefined, refusals: { ...state.refusals, [choice]: added.message } }));
      if (elsewhere()) say(`${hob.display_name} was not added. ${added.message}`);
      // Reading the hobs again shows a full workshop or taken ID.
      await reload();
      return;
    }
    const first = added.kind === "made" && added.hob === hob;
    if (added.kind === "lost") {
      const mine = added.sent.hob === hob;
      kept.set(state => ({ ...state, sending: false, sent: { ...added.sent, choice: mine ? choice : earlier!.choice, first: mine ? starter?.first : earlier!.first } }));
      if (!live.current) say(added.sent.state === "unsure"
        ? `The reply was lost, so we cannot tell whether ${added.sent.hob.display_name} was added. Open Add a hob to check.`
        : `${added.sent.hob.display_name} was not found after the reply was lost. Open Add a hob to send it again.`);
      return;
    }
    arrive(added.bot);
    void reload();
    const made = first ? choice : earlier!.choice;
    kept.set(state => ({ ...state, sending: false, sent: undefined, drafts: without(state.drafts, made) }));
    const who = added.bot.display_name || added.bot.id;
    // An older send landed, not the one just asked for.
    if (!first && !unsure && !sameHob(added.bot, hob)) {
      const message = `${who} arrived after all. ${hob.display_name} has not been added.`;
      kept.set(state => ({ ...state, arrived: message }));
      if (!live.current) say(message);
      return;
    }
    kept.set(state => ({ ...state, choice: undefined }));
    notify(`${who} created`);
    const task = first ? starter?.first : earlier?.first;
    if (live.current) navigate(`/bots/${encodeURIComponent(added.bot.id)}`, { state: task ? { firstTask: task } : undefined });
  }

  const label = unsure ? `Check for ${unsure}`
    : sent && sent.hob.id === draft.id ? `Send ${name} again`
    : `Welcome ${name || "them"} in`;

  const nameField = <Field label="Name" error={taken && starter ? `You already have a hob with the ID ${draft.id}. Try another name.` : undefined}>
    {props => <input {...props} value={draft.display_name} disabled={full} autoComplete="off"
      onChange={e => change({
        display_name: e.target.value,
        id: !draft.id || draft.id === hobId(draft.display_name) ? hobId(e.target.value) : draft.id,
      })} />}
  </Field>;
  const roleFields = <>
    <Field label="ID" hint="Lowercase letters, numbers and hyphens. It cannot be changed later."
      error={taken && !starter ? `You already have a hob with the ID ${draft.id}.` : undefined}>
      {props => <input {...props} className="mono" value={draft.id} maxLength={63} disabled={full} autoComplete="off" spellCheck={false}
        onChange={e => change({ id: e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "") })} />}
    </Field>
    <Field label="Description" hint="One line. Other hobs read this to decide what to hand it.">
      {props => <input {...props} value={draft.description} disabled={full} onChange={e => change({ description: e.target.value })} />}
    </Field>
    <Field label="Instructions" hint="Its standing brief: the role, not one job. It reads this every time.">
      {props => <textarea {...props} rows={7} value={draft.instructions} disabled={full} onChange={e => change({ instructions: e.target.value })} />}
    </Field>
  </>;

  return <div className="hb-add-hob"><div className="hb-add-hob-layout">
    <div className="hb-add-hob-list"><div className="hb-add-hob-cards" role="group" aria-label="Who to add" ref={cards}>
      {hobStarters.map((option, index) => {
        const art = painting(ART[index]);
        return <button key={option.name} type="button" className="hb-add-hob-card" aria-pressed={choice === option.name} onClick={e => pick(option.name, e)}>
          <span className="hb-add-hob-band" data-tint={art.tint}><img src={art.src} alt="" /></span>
          <span className="hb-add-hob-words"><strong>{option.name}</strong><span>{option.description}</span></span>
        </button>;
      })}
      <button type="button" className="hb-add-hob-card own" aria-pressed={choice === OWN} onClick={e => pick(OWN, e)}>
        <span className="hb-add-hob-words"><strong>Your own hob</strong><span>Write its role and instructions yourself</span></span>
      </button>
    </div></div>
    <section className="hb-add-hob-panel" aria-labelledby={headingId}>
      <h2 id={headingId} ref={heading} tabIndex={-1}>{starter?.name ?? "Your own hob"}</h2>
      {full && <Notice standing>This workshop already has {workshopCapacity} hobs. Move or remove one before adding another.</Notice>}
      {nameField}
      {!starter && roleFields}
      <div>
        <h3>Will be able to</h3>
        {!starter ? <p>The usual tools. Change one on its page and tools added later start off.</p>
          : tools.loading && !tools.data ? <p role="status">Checking this node’s tools…</p>
          : !tools.data ? <><p role="alert">Tools could not be listed. {tools.error?.message}</p>
            <Button onClick={() => { moveFocus(document.activeElement, heading.current); void tools.reload(); }}>Try again</Button></>
          : !available.length ? <p>Nothing yet. It needs one of these connected first: {missing.map(toolDisplayName).join(", ")}.</p>
          : <>
            {available.length > 4
              ? <ul>{available.map(tool => <li key={tool}>{toolDisplayName(tool)}</li>)}</ul>
              : <p>{sentence(available.map(toolDisplayName))}</p>}
            <p>Only the tools listed. Tools added later start off.</p>
            {!!missing.length && <p>Not available here, so it starts without: {missing.map(toolDisplayName).join(", ")}.</p>}
          </>}
      </div>
      {starter && <>
        <div>
          <h3>First message, ready to send</h3>
          <p>“{starter.first}”</p>
          <p className="hb-add-hob-note">Nothing is sent until you send it.</p>
        </div>
        <details open={roleOpen} onToggle={event => setRoleOpen(event.currentTarget.open)}>
          <summary>Role and instructions</summary>
          <div className="hb-add-hob-role">{roleFields}</div>
        </details>
      </>}
      {refusal && <Notice>{refusal}</Notice>}
      {arrived && <Notice>{arrived}</Notice>}
      {sent && <Notice>{sent.state === "unsure"
        ? `The reply was lost, and we cannot tell whether ${sent.hob.display_name} was added. Nothing more is sent until we can look.`
        : `The reply was lost. We looked, and did not find ${sent.hob.display_name} among your hobs. Sending it again will not add it twice.`}</Notice>}
      {reason && <p className="hb-add-hob-note" id={reasonId}>{reason}</p>}
      <Button tone="primary" busy={busy} disabled={!!reason && !unsure} describedBy={reason ? reasonId : undefined} onClick={() => void welcome()}>
        {busy ? "Welcoming…" : label}
      </Button>
      {team && <p className="hb-add-hob-note">Joins {team.name}.</p>}
    </section>
  </div></div>;
}
