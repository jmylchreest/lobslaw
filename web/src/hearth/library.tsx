import { useActionState, useEffect, useRef, useState, type FormEvent } from "react";
import { SubmitButton, useAsyncAction } from "../components/ui";
import { Link, useParams, useSearchParams } from "react-router-dom";
import { useDesk } from "../frame/DeskProvider";
import { Button } from "../ui/button";
import { Files, Portrait } from "./Hearth";
import { botName } from "./presentation";
import { date, hearthApi, labels, reportChatPath, type Artifact } from "./model";
import { Icon } from "./Icon";
import { ReportReading, readReportSections } from "./ReportReading";

export function Library() {
  const { state, team, bots } = useDesk();
  const [search, setSearch] = useState("");
  const [format, setFormat] = useState("");
  const [author, setAuthor] = useState("");
  const [sort, setSort] = useState("newest");
  const visible = (state.artifacts || []).filter(
    (a) =>
      (!team || a.team === team.id) &&
      (!author || a.bot === author) &&
      a.versions.some(
        (v) =>
          (!format || v.files?.some((f) => f.format === format)) &&
          [a.title, v.text, ...(v.files || []).map((f) => f.name)].some((t) =>
            t.toLowerCase().includes(search.toLowerCase()),
          ),
      ),
  );
  if (sort === "oldest") visible.reverse();
  return (
    <div className="hb-page hb-library">
      <h1>Files</h1>
      <p>Reports, briefs and files from every Hob. Reading or archiving a delivery never removes its files.</p>
      <div className="hb-library-filters">
        <input
          aria-label="Search files"
          placeholder="Search titles, reports or filenames…"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
        <select aria-label="Filter file type" value={format} onChange={(e) => setFormat(e.target.value)}>
          <option value="">All types</option>
          <option value="pdf">PDF</option>
          <option value="csv">CSV</option>
          <option value="md">Markdown</option>
        </select>
        <select aria-label="Filter by hob" value={author} onChange={(e) => setAuthor(e.target.value)}>
          <option value="">All hobs</option>
          {bots.map((b) => (
            <option key={b.id} value={b.id}>
              {b.display_name}
            </option>
          ))}
        </select>
        <select aria-label="Sort files" value={sort} onChange={(e) => setSort(e.target.value)}>
          <option value="newest">Newest first</option>
          <option value="oldest">Oldest first</option>
        </select>
      </div>
      <div className="hb-table hb-library-table">
        <div className="hb-table-head" aria-hidden="true">
          <span>Artifact</span>
          <span>By</span>
          <span>Updated</span>
          <span>Version</span>
          <span />
        </div>
        {visible.map((a) => {
          const latest = a.versions.at(-1)!;
          return (
            <Link key={a.id} to={`/artifacts/${encodeURIComponent(a.id)}`}>
              <div>
                <b>{a.title}</b>
                <small>
                  Report
                  {latest.files?.length ? ` · ${latest.files.map((f) => f.format.toUpperCase()).join(" · ")}` : ""}
                </small>
              </div>
              <span>{botName(bots, a.bot)}</span>
              <span>{date(latest.date)}</span>
              <span className="hb-version-label">
                v{latest.number}
                {latest.number === a.approved ? " · Approved" : ""}
              </span>
              <span className="hb-table-open">
                Open <Icon name="arrow" size={15} />
              </span>
            </Link>
          );
        })}
        {!visible.length && (
          <p className="hb-empty">
            {search || author || format ? "No files match those filters." : "No work has been delivered yet."}
          </p>
        )}
      </div>
      <p className="hb-library-foot">Older versions stay attached to the same artifact.</p>
    </div>
  );
}

export function ArtifactView() {
  const { artifactId = "" } = useParams();
  const { state, bots, user, mutate, setMessage } = useDesk();
  const [params, setParams] = useSearchParams();
  const a = state.artifacts?.find((x) => x.id === artifactId);
  const [revisions, setRevisions] = useState(false);
  const [text, setText] = useState("");
  const [account, setAccount] = useState("");
  const [target, setTarget] = useState("");
  const section = params.get("section");
  useEffect(() => {
    if (section === "followup" || section === "share")
      document.getElementById(`hb-${section}`)?.scrollIntoView({ block: "start" });
  }, [section, a?.id]);
  const version = a?.versions.find((x) => x.number === Number(params.get("version"))) || a?.versions.at(-1);
  const running = useRef(false);
  const { pending: updating, run } = useAsyncAction();
  const [, followUp, followingUp] = useActionState(async () => {
    try {
      await update(target ? "handoff" : "revise", { text, bot: target });
    } finally {
      running.current = false;
    }
  }, undefined);
  const [, share, sharing] = useActionState(async () => {
    try {
      await update("share", { account: `user:${account.trim().replace(/^user:/, "")}` });
    } finally {
      running.current = false;
    }
  }, undefined);

  function beginSubmit(event: FormEvent<HTMLFormElement>) {
    if (running.current) {
      event.preventDefault();
      return;
    }
    running.current = true;
  }

  function action(kind: string, extra: object = {}) {
    if (running.current) return;
    running.current = true;
    run(async () => {
      try {
        await update(kind, extra);
      } finally {
        running.current = false;
      }
    });
  }

  async function update(kind: string, extra: object = {}) {
    if (!a || !version) return;
    try {
      await mutate(`artifacts/${encodeURIComponent(a.id)}`, {
        action: kind,
        expected: a.approved || 0,
        version: version.number,
        ...extra,
      });
      setMessage(
        kind === "revise"
          ? "Revision queued. It will appear in your Inbox."
          : kind === "handoff"
            ? "Handoff queued."
            : kind === "share"
              ? "Access granted. Send the restricted link to that account."
              : "Artifact updated.",
      );
      if (kind === "revise" || kind === "handoff") setText("");
    } catch (error) {
      setMessage((error as Error).message);
    }
  }

  if (!a || !version) return <p className="hb-empty">Artifact not found.</p>;
  const base =
    a.versions.find((x) => x.number === version.base) || a.versions.find((x) => x.number === version.number - 1);
  const name = botName(bots, a.bot);
  const job = state.jobs?.find((j) => j.id === version.job);
  const compare = Boolean(revisions && base);
  const sections = readReportSections(version.text, state.demo);
  return (
    <div className="hb-artifact-page">
      <div className="hb-artifact-bar">
        <nav className="hb-breadcrumb" aria-label="Breadcrumb">
          <Link to="/artifacts">
            <Icon name="back" size={16} /> Files
          </Link>
          <span>/</span>
          <strong>{name}’s report</strong>
        </nav>
        <a href="#hb-share" className="hb-icon-btn" aria-label="Share report">
          <Icon name="share" />
        </a>
      </div>
      <div className={`hb-page hb-artifact-layout${compare ? " comparing" : ""}`}>
        <div className="hb-artifact-main">
          <div className="hb-reader-heading">
            <div className="hb-report-title">
              <Portrait bot={a.bot} state="delivered" size={76} />
              <div>
                <div className="hb-eyebrow">
                  {compare ? "Version comparison" : sections?.sample ? "Sample report" : "Report"}{" "}
                  <span className="hb-badge">{version.number === a.approved ? "Approved" : "Ready to read"}</span>
                </div>
                <h1>{compare ? "A second look, with your changes." : a.title}</h1>
                <p>
                  {name} delivered · {date(version.date)} · v{version.number}
                </p>
              </div>
            </div>
            <label className="hb-version-picker">
              Version
              <select value={version.number} onChange={(e) => setParams({ version: e.target.value })}>
                {a.versions.map((v) => (
                  <option key={v.number} value={v.number}>
                    v{v.number}
                    {v.number === a.approved ? " · Approved" : ""}
                  </option>
                ))}
              </select>
            </label>
          </div>
          {compare && job && (
            <div className="hb-changes-note">
              <strong>You asked:</strong> {job.outcome}
            </div>
          )}
          <div className={`hb-artifact-spread ${compare ? "compare" : ""}`}>
            {compare && base && (
              <article className="hb-card hb-artifact-paper">
                <div className="hb-eyebrow">Original</div>
                <h2>Version {base.number}</h2>
                <ReportReading key={base.number} text={base.text} demo={state.demo} />
                <Files artifact={a} version={base.number} />
              </article>
            )}
            <article className="hb-card hb-artifact-paper">
              {compare && <h2>Version {version.number}</h2>}
              <ReportReading key={version.number} text={version.text} sections={sections} />
              <Files artifact={a} version={version.number} />
            </article>
          </div>
          <div className="hb-actions hb-artifact-actions">
            {bots.some((b) => b.id === a.bot) && (
              <Link className="hb-btn" to={reportChatPath(a, version.number)}>
                <Icon name="chat" size={17} /> Ask {name}
              </Link>
            )}
            {a.approved !== version.number && (
              <Button tone="primary" onClick={() => action("approve")}>
                Approve v{version.number}
              </Button>
            )}
            <a className="hb-btn" href="#hb-followup">
              Request changes
            </a>
            {base && (
              <Button onClick={() => setRevisions(!revisions)}>
                {revisions ? "Close comparison" : "Compare versions"}
              </Button>
            )}
          </div>
          <div id="hb-followup" className="hb-card stack">
            <h2>Follow up on this version</h2>
            <form action={followUp} onSubmit={beginSubmit}>
              <label htmlFor="hb-revision">What would you like changed or reviewed?</label>
              <textarea
                id="hb-revision"
                required
                maxLength={4000}
                rows={3}
                value={text}
                onChange={(e) => setText(e.target.value)}
              />
              <div className="hb-toolbar">
                <label>
                  Who should take it?
                  <select value={target} onChange={(e) => setTarget(e.target.value)}>
                    <option value="">Ask {name} for changes</option>
                    {bots
                      .filter((b) => b.enabled && b.id !== a.bot)
                      .map((b) => (
                        <option value={b.id} key={b.id}>
                          Hand off to {b.display_name}
                        </option>
                      ))}
                  </select>
                </label>
                <SubmitButton
                  className="hb-btn primary"
                  busy={followingUp}
                  disabled={updating || sharing}
                  pendingLabel={target ? "Hand off" : "Request revision"}
                >
                  {target ? "Hand off" : "Request revision"}
                </SubmitButton>
              </div>
            </form>
          </div>
        </div>
        <aside className="hb-artifact-aside">
          <section className="hb-card stack">
            <h2>Who passed it along</h2>
            <div className="hb-handoff">
              <div>
                <Portrait bot={a.bot} size={42} />
                <strong>{name}</strong>
                <small>Did the work</small>
              </div>
              <Icon name="arrow" />
              <div>
                <span className="hb-user">
                  {user
                    .replace(/^user:/, "")
                    .slice(0, 1)
                    .toUpperCase()}
                </span>
                <strong>You</strong>
                <small>To read</small>
              </div>
            </div>
          </section>
          <section className="hb-card stack">
            <h2>What happened</h2>
            <ol className="hb-report-timeline">
              <li>
                <Icon name="check" size={15} />
                <div>
                  <strong>Delivered to your Inbox</strong>
                  <small>{date(version.date)}</small>
                </div>
              </li>
              {job && (
                <li>
                  <Icon name="clock" size={15} />
                  <div>
                    <strong>Job assigned</strong>
                    <small>{date(job.created)}</small>
                  </div>
                </li>
              )}
            </ol>
            {job && (
              <Link to={`/jobs/${encodeURIComponent(job.id)}`}>
                View work record · {labels[job.state] || job.state}
              </Link>
            )}
          </section>
          <section id="hb-share" className="hb-card stack">
            <h2>Share an approved version</h2>
            {a.approved === version.number ? (
              <form action={share} onSubmit={beginSubmit}>
                <label htmlFor="hb-account">Hob account{state.demo ? " (try reviewer)" : ""}</label>
                <input id="hb-account" required value={account} onChange={(e) => setAccount(e.target.value)} />
                <SubmitButton
                  className="hb-btn primary"
                  busy={sharing}
                  disabled={updating || followingUp}
                  pendingLabel="Grant access"
                >
                  Grant access
                </SubmitButton>
              </form>
            ) : (
              <p>Approve this version to share it.</p>
            )}
            {Object.entries(a.shares || {}).map(([who, v]) => (
              <div className="hb-byline" key={who}>
                <span>
                  {who} · v{v}
                </span>
                <Button onClick={() => action("revoke", { account: who })}>Revoke</Button>
              </div>
            ))}
            {Object.keys(a.shares || {}).length > 0 && (
              <label>
                Restricted link
                <input
                  readOnly
                  value={`${window.location.origin}/shared/${encodeURIComponent(a.id)}`}
                  onFocus={(e) => e.target.select()}
                />
              </label>
            )}
          </section>
        </aside>
      </div>
    </div>
  );
}

export function Shared(){
  const {state}=useDesk();
  const {artifactId=""}=useParams(); const [a,setA]=useState<Artifact>(),[error,setError]=useState("");
  useEffect(()=>{let live=true;setA(undefined);setError("");void hearthApi.get<Artifact>(`shared/${encodeURIComponent(artifactId)}`).then(v=>{if(live)setA(v)}).catch(()=>{if(live)setError("This version is unavailable to your account.")});return()=>{live=false}},[artifactId]);
  const v=a?.versions[0];return <div className="hb-page">{a&&v?<><div className="hb-eyebrow">Shared report · v{v.number}</div><h1>{a.title}</h1><article className="hb-card stack"><ReportReading key={v.number} text={v.text} demo={state.demo}/><Files artifact={a} version={v.number} shared/></article></>:<p role="status">{error||"Opening shared report…"}</p>}</div>;
}
