import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { api, type Group } from "../api";
import { Page } from "../App";
import { Err, useLoad } from "../components/ui";
import { Mascot } from "../components/Mascot";
import { botVars } from "../theme";
import { useFeedback } from "../components/Motion";
import { hobStarters } from "../hearth/hobStarters";
import { HobPortrait, workshopCapacity } from "../hearth/HobPortrait";

export function NewBot({ group, onCreated, hearth = false }: { group?: Group; onCreated: () => void | Promise<void>; hearth?: boolean }) {
  const nav = useNavigate();
  const [f, setF] = useState({ id: "", display_name: "", description: "", instructions: "" });
  const [busy, setBusy] = useState(false);
  const [starter, setStarter] = useState<(typeof hobStarters)[number]>();
  const available = useLoad(() => hearth ? api.tools() : Promise.resolve([]), [hearth]);
  const suggested = starter?.tools.filter(name => available.data?.some(tool => tool.name === name));
  const full = hearth && (group?.bots ?? 0) >= workshopCapacity;
  const [error, setError] = useState<Error | null>(null);
  const notify = useFeedback();

  async function submit() {
    if (busy || full || (starter && !suggested?.length)) return;
    setBusy(true); setError(null);
    try {
      const bot = await api.createBot({
        group_id: group?.id,
        id: f.id.trim(), display_name: f.display_name.trim() || f.id.trim(),
        description: f.description.trim(), instructions: f.instructions.trim(),
        ...(starter ? { tools: suggested } : {}),
      });
      await onCreated();
      notify(`${bot.display_name || bot.id} created`);
      nav(`/bots/${bot.id}`, { state: starter ? { firstTask: starter.first } : undefined });
    } catch (e) { setError(e as Error); } finally { setBusy(false); }
  }

  return (
    <Page title={hearth ? "Add an agent" : "New bot"} sub={group ? `A specialist for ${group.name}.` : "A specialist with its own memory, tools and queue."}>
      {full && <p role="status" className="hb-notice">This workshop already has {workshopCapacity} hobs. Move or remove one before adding another.</p>}
      {hearth && !full && <section className="hb-starters" aria-label="Ready-made hobs">
        {hobStarters.map(option => <button type="button" key={option.name} className="hb-btn" aria-pressed={starter === option} onClick={() => {
          setStarter(option);
          setF({ id: slug(option.name), display_name: option.name, description: option.job, instructions: option.brief });
        }}><strong>{option.name}</strong><small>{option.job}</small></button>)}
        <button type="button" className="hb-btn" aria-pressed={!starter} onClick={() => setStarter(undefined)}>Custom hob</button>
      </section>}
      <div className="card pad col gap-lg" style={{ maxWidth: 620, ...botVars(f.id || "new") }}>
        {/* The avatar updates as they type. It is the fastest way to
            convey that a bot is an identity rather than a row. */}
        <div className="row gap">
          {hearth ? <HobPortrait bot={f.id || "new"} size={46}/> : <Mascot id={f.id || "new"} size={46} />}
          <div>
            <div style={{ fontWeight: 600, fontSize: 16 }}>{f.display_name || f.id || "Unnamed"}</div>
            <div className="meta mono">bot:{f.id || "…"}</div>
          </div>
        </div>
        {starter && <div className="field">
          <strong>Suggested tools</strong><span>{starter.tools.join(", ")}</span>
          <p className="hint">{available.loading ? "Checking this node’s tools…" : suggested?.length ? `Available here: ${suggested.join(", ")}.` : "Connect a suggested tool before creating this starter."}</p>
          <strong>First task</strong><span>{starter.first}</span>
        </div>}

        <div className="field">
          <label htmlFor="new-bot-id">{hearth ? "Agent ID" : "Id"}</label>
          <input id="new-bot-id" className="in mono" value={f.id} placeholder="engineering"
            onChange={(e) => setF({ ...f, id: e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "") })} />
          <div className="hint">Lowercase, hyphens allowed. Becomes the bot's identity and cannot be changed.</div>
        </div>
        <div className="field">
          <label htmlFor="new-bot-name">Display name</label>
          <input id="new-bot-name" className="in" value={f.display_name} placeholder="Engineering"
            onChange={(e) => setF({ ...f, display_name: e.target.value, id: hearth && (!f.id || f.id === slug(f.display_name)) ? slug(e.target.value) : f.id })} />
        </div>
        <div className="field">
          <label htmlFor="new-bot-description">Description</label>
          <input id="new-bot-description" className="in" value={f.description} placeholder="Builds and ships the product."
            onChange={(e) => setF({ ...f, description: e.target.value })} />
          <div className="hint">One line. Other bots read this to decide who to hand work to.</div>
        </div>
        <div className="field">
          <label htmlFor="new-bot-instructions">Instructions</label>
          <textarea id="new-bot-instructions" className="ta" rows={6} value={f.instructions}
            placeholder="You are the engineer for XYZ. You own the build, the deploy pipeline and the cluster."
            onChange={(e) => setF({ ...f, instructions: e.target.value })} />
          <div className="hint">Its standing brief — the role, not a task. Rides on every turn it takes.</div>
        </div>

        {error && <Err error={error} />}

        <div className="row gap-sm">
          <button className="btn primary" onClick={submit} disabled={busy || full || !f.id || !f.instructions || (!!starter && !suggested?.length)}>
            {busy ? <><span className="btn-spinner" aria-hidden="true" />Creating…</> : hearth ? "Create agent" : "Create"}
          </button>
          <span className="meta">{starter ? "Starts with the available suggested tools." : "Starts with every tool this node has. Narrow that on its page."}</span>
        </div>
      </div>
    </Page>
  );
}

function slug(name: string) { return name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0,63); }
