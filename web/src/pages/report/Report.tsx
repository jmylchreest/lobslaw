import { personName } from "../../lib/personName";
import { use, useEffect, useRef, useState } from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { ChangeRequest, focusChangeRequest } from "../../features/change-request";
import { DownloadButton } from "../../features/download-button";
import { ClearedEntry, ReportCompare, ReportDocument, ReportVersion, WorkRecord } from "../../features/report-document";
import { SharePanel } from "../../features/share-panel";
import { Beside } from "../../frame/beside";
import { useDesk } from "../../frame/DeskProvider";
import { reportChatPath } from "../../lib/model";
import { botName } from "../../lib/presentation";
import { readReportSections } from "../../features/report-reading";
import { moveFocus } from "../../lib/focus";
import { arrivedSince, reportVisit, type ReportVisit } from "../../lib/reportVisit";
import { ReaderPage } from "../../templates/reader-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Menu } from "../../ui/menu";
import { Notice } from "../../ui/notice";
import { SelectPill } from "../../ui/select-pill";
import { useReportDeliveries } from "./useReportDeliveries";
import { useReportUpdates } from "./useReportUpdates";
import { written } from "./written";

const files = { to: "/artifacts", label: "All files" };

/** Keyed, so nothing typed or open carries over to another report. */
export function Report() {
  const { artifactId = "" } = useParams();
  return <ReportView key={artifactId} artifactId={artifactId} />;
}

export function ReportView({ artifactId }: { artifactId: string }) {
  const { state, bots, setMessage, user, userName } = useDesk();
  const beside = use(Beside);
  const [params, setParams] = useSearchParams();
  const a = state.artifacts?.find(x => x.id === artifactId);
  const [was, setWas] = useState<ReportVisit>();
  const numbers = a?.versions.map(x => x.number);
  const visit = numbers?.length ? reportVisit(was, params.get("version"), numbers) : undefined;
  if (visit && visit !== was) setWas(visit);
  const version = a?.versions.find(x => x.number === visit?.shown);
  const delivery = useReportDeliveries(a?.id, version?.number);
  const [comparing, setComparing] = useState<number>();
  // Choosing another version closes the comparison.
  if (comparing && comparing !== version?.number) setComparing(undefined);
  const base = version && (a?.versions.find(x => x.number === version.base) || a?.versions.find(x => x.number === version.number - 1));
  const compare = !!base && comparing === version.number;
  const updates = useReportUpdates(artifactId, a, version, !compare);
  const section = params.get("section");
  const shareButton = useRef<HTMLButtonElement>(null);
  const compareButton = useRef<HTMLButtonElement>(null);
  const closeButton = useRef<HTMLButtonElement>(null);
  const picker = useRef<HTMLSelectElement>(null);
  const compared = useRef(compare);
  useEffect(() => { if (section === "followup") focusChangeRequest(); }, [section, a?.id]);
  // Opening or closing a comparison swaps the button that had focus.
  useEffect(() => {
    if (compared.current === compare) return;
    compared.current = compare;
    moveFocus(null, compare ? closeButton.current : compareButton.current ?? picker.current, {});
  }, [compare]);

  if (!a || !version) return <ReaderPage title="Report not found" back={files} status="That report isn’t here.">
    <ButtonLink to="/artifacts">Look in Files</ButtonLink>
  </ReaderPage>;

  const name = botName(bots, a.bot);
  const job = state.jobs?.find(j => j.id === version.job);
  const kept = a.approved === version.number;
  const sharing = section === "share" && !compare;

  function setParam(key: string, value: string | null, replace = false) {
    const next = new URLSearchParams(params);
    if (value === null) next.delete(key);
    else next.set(key, value);
    setParams(next, { replace });
  }
  function choose(number: number) {
    const asked = String(number);
    // The address may have named it before it arrived.
    if (visit?.asked === asked) setWas({ ...visit, shown: number, known: Math.max(visit.known, number) });
    else setParam("version", asked);
  }
  function closeSharing() {
    setParam("section", null, true);
    shareButton.current?.focus();
  }

  function keepVersion() {
    const from = document.activeElement;
    updates.keep(() => moveFocus(from, picker.current ?? closeButton.current));
  }

  const arrived = visit && numbers && arrivedSince(visit, numbers);
  const news = arrived && <Notice standing action={<Button onClick={() => {
    choose(arrived);
    // This button leaves with the news.
    moveFocus(document.activeElement, picker.current);
  }}>Show version {arrived}</Button>}>Version {arrived} is here.</Notice>;

  const keep = !kept && <Button tone="primary" icon="check" disabled={updates.sharing || updates.followingUp} onClick={keepVersion}>{compare ? `Keep version ${version.number}` : "Keep it"}</Button>;

  if (compare) return <ReaderPage title={a.title} intro={job && `You asked: “${job.outcome}”`} wide
    start={<Button ref={closeButton} icon="back" onClick={() => setComparing(undefined)}>Close comparison</Button>}
    bar={keep} news={news}>
    <ReportCompare>
      <ReportVersion key={base.number} artifact={a.id} version={base} demo={state.demo} />
      <ReportVersion key={version.number} artifact={a.id} version={version} demo={state.demo} />
    </ReportCompare>
  </ReaderPage>;

  return <ReaderPage title={a.title} back={files} news={news}
    eyebrow={`${name}, ${written(version.date)}${readReportSections(version.text, state.demo)?.sample ? " · Sample report" : ""}`}
    start={<SelectPill ref={picker} label="Version" icon={kept ? "check" : undefined} value={String(version.number)}
      onChange={value => choose(Number(value))}
      options={a.versions.map(v => ({ value: String(v.number), label: `Version ${v.number}${v.number === a.approved ? ", kept" : ""}` }))} />}
    end={<>
      <DownloadButton artifact={a.id} version={version.number} files={version.files} />
      <Button ref={shareButton} tone={sharing ? "primary" : ""} icon="share" expanded={sharing} controls={sharing ? "hb-share" : undefined}
        onClick={() => sharing ? closeSharing() : setParam("section", "share", true)}>Share</Button>
      <Menu label="More actions" icon="more" iconOnly items={[{ label: "Ask for changes", icon: "chat", onSelect: focusChangeRequest }, ...delivery.items]} />
    </>}
    bar={<>
      {bots.some(b => b.id === a.bot) && (beside
        ? <Button icon="chat" onClick={() => beside.ask(a.bot, { id: a.id, version: version.number })}>Ask {name}</Button>
        : <ButtonLink to={reportChatPath(a, version.number)} icon="chat">Ask {name}</ButtonLink>)}
      {base && <Button ref={compareButton} onClick={() => setComparing(version.number)}>Compare</Button>}
      {keep}
    </>}
    aside={sharing && <SharePanel personOf={id => personName(id, user, userName, bots)} id="hb-share" version={version.number} kept={kept} demo={state.demo} shares={a.shares || {}}
      link={Object.keys(a.shares || {}).length ? `${window.location.origin}/shared/${encodeURIComponent(a.id)}` : ""} account={updates.account} onAccount={updates.setAccount}
      action={updates.share} onSubmit={updates.beginSubmit} busy={updates.sharing} disabled={updates.updating || updates.followingUp}
      onStop={updates.revoke} onAnnounce={setMessage} onClose={closeSharing} />}>
    <ReportDocument key={version.number} text={version.text} demo={state.demo} />
    {job && <WorkRecord job={job} />}
    {delivery.cleared && <ClearedEntry />}
    <ChangeRequest hob={name} others={bots.filter(b => b.enabled && b.id !== a.bot).map(b => ({ id: b.id, name: b.display_name || b.id }))}
      text={updates.text} onText={updates.setText} target={updates.target} onTarget={updates.setTarget}
      action={updates.followUp} onSubmit={updates.beginSubmit} busy={updates.followingUp} disabled={updates.updating || updates.sharing} problem={updates.problem} />
  </ReaderPage>;
}
