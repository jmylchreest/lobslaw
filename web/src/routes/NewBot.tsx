import { useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api, type Group } from "../api";
import { Page } from "../App";
import { Err, useAsyncAction, useLoad } from "../components/ui";
import { Mascot } from "../components/Mascot";
import { botVars } from "../theme";
import { useFeedback } from "../components/Motion";
import { toolDisplayName } from "../toolNames";
import { hobStarters } from "../hearth/hobStarters";
import { HobPortrait, workshopCapacity } from "../hearth/HobPortrait";

export function NewBot({
  group,
  onCreated,
  hearth = false,
}: {
  group?: Group;
  onCreated: () => void | Promise<void>;
  hearth?: boolean;
}) {
  const nav = useNavigate();
  const [f, setF] = useState({ id: "", display_name: "", description: "", instructions: "" });
  const { pending: busy, run } = useAsyncAction();
  const [starter, setStarter] = useState<(typeof hobStarters)[number]>();
  const [editing, setEditing] = useState(!hearth);
  const available = useLoad(() => (hearth ? api.tools() : Promise.resolve([])), [hearth]);
  const suggested = starter?.tools.filter((name) => available.data?.some((tool) => tool.name === name));
  const full = hearth && (group?.bots ?? 0) >= workshopCapacity;
  const [error, setError] = useState<Error | null>(null);
  const notify = useFeedback();

  function choose(option?: (typeof hobStarters)[number]) {
    setStarter(option);
    setF(
      option
        ? { id: slug(option.name), display_name: option.name, description: option.job, instructions: option.brief }
        : { id: "", display_name: "", description: "", instructions: "" },
    );
    setError(null);
    setEditing(true);
  }

  // Home's first run names the hob it offered.
  const [params] = useSearchParams();
  useEffect(() => {
    const asked = hearth && hobStarters.find(option => option.name === params.get("starter"));
    if (asked) choose(asked);
  }, []);

  function submit() {
    if (busy || full || (starter && !suggested?.length)) return;
    setError(null);
    run(create);
  }

  async function create() {
    try {
      const bot = await api.createBot({
        group_id: group?.id,
        id: f.id.trim(),
        display_name: f.display_name.trim() || f.id.trim(),
        description: f.description.trim(),
        instructions: f.instructions.trim(),
        ...(starter ? { tools: suggested } : {}),
      });
      await onCreated();
      notify(`${bot.display_name || bot.id} created`);
      nav(`/bots/${encodeURIComponent(bot.id)}`, { state: starter ? { firstTask: starter.first } : undefined });
    } catch (e) {
      setError(e as Error);
    }
  }

  if (hearth && !editing)
    return (
      <Page title="Hob catalog" sub="Choose a starting point for your workshop, then make it yours.">
        <div className="hb-catalog">
          <div className="hb-catalog-heading">
            <h2>Ready-made hobs</h2>
            {group && (
              <span>
                {group.bots} of {workshopCapacity} places filled in {group.name}
              </span>
            )}
          </div>
          {full && (
            <p role="status" className="hb-notice">
              This workshop already has {workshopCapacity} hobs. Move or remove one before adding another.
            </p>
          )}
          <div className="hb-catalog-grid">
            {hobStarters.map((option, index) => (
              <article key={option.name} className="hb-catalog-card">
                <div className="hb-catalog-identity">
                  <HobPortrait bot={slug(option.name)} slot={index + 3} size={64} />
                  <div>
                    <h3>{option.name}</h3>
                    <small>{option.job}</small>
                  </div>
                </div>
                <p>{option.description}</p>
                <div>
                  <strong>Suggested tools</strong>
                  <ul aria-label={`Tools for ${option.name}`}>
                    {option.tools.map((tool) => (
                      <li key={tool}>{toolDisplayName(tool)}</li>
                    ))}
                  </ul>
                </div>
                <div className="hb-catalog-task">
                  <strong>First task</strong>
                  <p>{option.first}</p>
                </div>
                <button className="hb-btn" type="button" disabled={full} onClick={() => choose(option)}>
                  Choose {option.name}
                </button>
              </article>
            ))}
          </div>
          <section className="hb-catalog-custom">
            <div>
              <h2>Make your own hob</h2>
              <p>Start with a blank brief. Give your hob a name, a role, and instructions for how it should work.</p>
            </div>
            <button className="hb-btn primary" type="button" disabled={full} onClick={() => choose()}>
              Make your own
            </button>
          </section>
        </div>
      </Page>
    );

  return (
    <Page
      title={hearth ? (starter ? `Make ${starter.name} yours` : "Make your own hob") : "New bot"}
      sub={group ? `A specialist for ${group.name}.` : "A specialist with its own memory, tools and queue."}
    >
      {hearth && (
        <button type="button" className="hb-btn hb-catalog-back" disabled={busy} onClick={() => setEditing(false)}>
          ← Back to catalog
        </button>
      )}
      {full && (
        <p role="status" className="hb-notice">
          This workshop already has {workshopCapacity} hobs. Move or remove one before adding another.
        </p>
      )}
      <div className="card pad col gap-lg" style={{ maxWidth: 620, ...botVars(f.id || "new") }}>
        {/* The avatar updates as they type. It is the fastest way to
            convey that a bot is an identity rather than a row. */}
        <div className="row gap">
          {hearth ? <HobPortrait bot={f.id || "new"} size={46} /> : <Mascot id={f.id || "new"} size={46} />}
          <div>
            <div style={{ fontWeight: 600, fontSize: 16 }}>{f.display_name || f.id || "Unnamed"}</div>
            <div className="meta mono">bot:{f.id || "…"}</div>
          </div>
        </div>
        {starter && (
          <div className="field">
            <strong>Suggested tools</strong>
            <span>{starter.tools.map(toolDisplayName).join(", ")}</span>
            <p className="hint">
              {available.loading
                ? "Checking this node’s tools…"
                : available.error
                  ? "Could not load this node’s tools."
                  : suggested?.length
                    ? `Available here: ${suggested.map(toolDisplayName).join(", ")}.`
                    : "Connect a suggested tool before creating this starter."}
            </p>
            {available.error && (
              <button type="button" className="hb-btn" onClick={() => void available.reload()}>
                Retry tools
              </button>
            )}
            <strong>First task</strong>
            <span>{starter.first}</span>
          </div>
        )}

        <div className="field">
          <label htmlFor="new-bot-id">{hearth ? "Agent ID" : "Id"}</label>
          <input
            id="new-bot-id"
            className="in mono"
            value={f.id}
            placeholder="engineering"
            onChange={(e) => setF({ ...f, id: e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "") })}
          />
          <div className="hint">Lowercase, hyphens allowed. Becomes the bot's identity and cannot be changed.</div>
        </div>
        <div className="field">
          <label htmlFor="new-bot-name">Display name</label>
          <input
            id="new-bot-name"
            className="in"
            value={f.display_name}
            placeholder="Engineering"
            onChange={(e) =>
              setF({
                ...f,
                display_name: e.target.value,
                id: hearth && (!f.id || f.id === slug(f.display_name)) ? slug(e.target.value) : f.id,
              })
            }
          />
        </div>
        <div className="field">
          <label htmlFor="new-bot-description">Description</label>
          <input
            id="new-bot-description"
            className="in"
            value={f.description}
            placeholder="Builds and ships the product."
            onChange={(e) => setF({ ...f, description: e.target.value })}
          />
          <div className="hint">One line. Other bots read this to decide who to hand work to.</div>
        </div>
        <div className="field">
          <label htmlFor="new-bot-instructions">Instructions</label>
          <textarea
            id="new-bot-instructions"
            className="ta"
            rows={6}
            value={f.instructions}
            placeholder="You are the engineer for XYZ. You own the build, the deploy pipeline and the cluster."
            onChange={(e) => setF({ ...f, instructions: e.target.value })}
          />
          <div className="hint">Its standing brief — the role, not a task. Rides on every turn it takes.</div>
        </div>

        {error && <Err error={error} />}

        <div className="row gap-sm">
          <button
            className="btn primary"
            onClick={submit}
            disabled={busy || full || !f.id || !f.instructions || (!!starter && !suggested?.length)}
          >
            {busy ? (
              <>
                <span className="btn-spinner" aria-hidden="true" />
                Creating…
              </>
            ) : hearth ? (
              "Create agent"
            ) : (
              "Create"
            )}
          </button>
          <span className="meta">
            {starter
              ? "Starts with the available suggested tools."
              : "Starts with every tool this node has. Narrow that on its page."}
          </span>
        </div>
      </div>
    </Page>
  );
}

function slug(name: string) { return name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0,63); }
