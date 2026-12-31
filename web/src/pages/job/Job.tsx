import { useRef, useState } from "react";
import { useParams } from "react-router-dom";
import { useChatSessions } from "../../components/ChatSessions";
import { JobBoard } from "../../features/job-board";
import { JobBrief } from "../../features/job-brief";
import { JobConversation, type JobConversationHandle } from "../../features/job-conversation";
import { JobRecord } from "../../features/job-record";
import { useDesk } from "../../frame/DeskProvider";
import { ALL_JOBS_PATH, jobThreads, threadLabel, type JobThread } from "../../hearth/jobThreads";
import { date, hearthApi, type Snapshot } from "../../hearth/model";
import { botName, isActiveJob } from "../../hearth/presentation";
import { serverNow } from "../../hearth/progress";
import { TeachOnce } from "../../hearth/TeachOnce";
import { usePhoneLayout } from "../../hearth/WorkspaceHeader";
import { personName } from "../../hearth/WorkspaceIdentity";
import { moveFocus } from "../../lib/focus";
import { jobIntro, jobSource, recordRows, threadEntries } from "../../lib/jobView";
import { ScenePage } from "../../templates/scene-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Card } from "../../ui/card";
import { LinkList } from "../../ui/link-list";

const OTHERS_SHOWN = 5;

/** One job, whether its address names the job or its thread. */
export function Job() {
  const { jobId, threadId } = useParams();
  const id = jobId ?? threadId;
  const { state, threads } = useDesk();
  // Alerts can name a job from another workshop, which the threads leave out.
  const thread = threads.find(t => t.id === id)
    ?? jobThreads({ jobs: (state.jobs ?? []).filter(job => job.id === id), live: [], deliveries: state.deliveries ?? [] })[0];
  if (thread) return <JobView key={thread.id} thread={thread} />;
  return <NoJob chat={!!threadId} />;
}

/** Nothing is called missing before it has been looked for. */
export function NoJob({ chat }: { chat: boolean }) {
  const { read, check } = useDesk();
  // Shared-out work only shows up in activity and the hobs.
  const looked = chat ? [read.workspace, read.hobs, read.activity] : [read.workspace];
  const back = <ButtonLink to={ALL_JOBS_PATH}>All jobs</ButtonLink>;
  if (looked.includes(undefined)) return <ScenePage title="Opening the job…">{null}</ScenePage>;
  if (looked.includes(false)) return <ScenePage title="Couldn’t check for this job" intro="Some records did not load." actions={<><Button onClick={() => void check()}>Try again</Button>{back}</>}>{null}</ScenePage>;
  const intro = looked.includes("part") ? "It isn’t in the latest hob activity, which is all that was checked." : "This job isn’t in the workshop now.";
  return <ScenePage title="Job not found" intro={intro} actions={back}>{null}</ScenePage>;
}

export function JobView({ thread }: { thread: JobThread }) {
  const { state, bots, roster, team, groups, setGroup, user, coordinator, taskRecords, jobStops, restarting, setRestarting, mutate, reload, setMessage } = useDesk();
  const { sessions } = useChatSessions();
  const phone = usePhoneLayout();
  const talk = useRef<JobConversationHandle>(null);
  const [busy, setBusy] = useState(false);
  const acting = useRef(false);
  const { job } = thread;
  const hob = (bot: string) => botName(roster, bot);
  const name = hob(thread.bot);
  // Another workshop's hob, or a deleted one, has no pages here.
  const here = bots.some(bot => bot.id === thread.bot);
  const elsewhere = job && team && job.team !== team.id ? groups.find(group => group.id === job.team) : undefined;
  const now = serverNow(state);
  const sources = { deliveries: state.deliveries ?? [], artifacts: state.artifacts, progress: state.progress, approvals: taskRecords, demo: state.demo, now };
  const entries = threadEntries(thread, sources, sessions[thread.bot]?.messages ?? []);
  const request = entries.find(entry => entry.kind === "request")?.text;
  const source = jobSource(job, { jobs: state.jobs ?? [], artifacts: state.artifacts ?? [], lead: coordinator?.id });
  const label = threadLabel(thread);
  const others = job ? jobThreads({ jobs: (state.jobs ?? []).filter(other => other.bot === job.bot && other.id !== job.id), live: [], deliveries: sources.deliveries }).reverse() : [];
  const restarted = job && state.jobs?.filter(other => other.origin === `retry:${job.id}`).sort((a, b) => b.created.localeCompare(a.created))[0];
  // A started job shows as working until the stop lands.
  const stopping = !!job && job.state === "working" && jobStops.has(job.id);
  const path = job && `jobs/${encodeURIComponent(job.id)}`;

  async function cancel() {
    await mutate(path!, { action: "cancel" });
    jobStops.add(job!.id);
  }

  // Looks before and after, so a lost reply can't start it twice.
  async function startAgain() {
    setRestarting(job!.id, true);
    try { await restart(); } finally { setRestarting(job!.id, false); }
  }

  async function restart() {
    const started = async () => (await hearthApi.get<Snapshot>()).jobs?.some(other => other.origin === `retry:${job!.id}`);
    if (await started()) return reload();
    try {
      await mutate(path!, { action: "retry" });
    } catch (error) {
      if (!await started().catch(() => false)) throw error;
      await reload();
    }
    setMessage("Started again as a new job.");
  }

  function act(action: () => Promise<void>) {
    if (acting.current) return;
    acting.current = true;
    setBusy(true);
    setMessage("");
    void action()
      .catch((error: Error) => setMessage(error.message))
      .finally(() => { acting.current = false; setBusy(false); });
  }
  const stop = () => { if (window.confirm("Stop this job? Work already performed cannot be undone.")) act(cancel); };
  const over = !!job && ["failed", "cancelled", "denied"].includes(job.state);
  const startingAgain = !!job && restarting.has(job.id);
  const open = (workshop: string) => {
    // The button goes with the move, so the heading takes the keyboard.
    moveFocus(document.activeElement, document.querySelector<HTMLElement>("#hearth-main h1"));
    setGroup(workshop);
  };

  return <ScenePage close title={thread.title} intro={jobIntro(thread, name, state.progress, { now, stopping })}
    actions={elsewhere && <Button onClick={() => open(elsewhere.id)}>{`Open ${elsewhere.name}`}</Button>}>
    <JobBoard stacked={phone}
      talk={<JobConversation ref={talk} thread={thread} name={name} you={personName(user) || "You"} lead={coordinator?.id} botName={hob} reachable={here}
        startedBy={source.asked ? undefined : source.by} {...sources} />}
      record={<JobRecord title={thread.live ? "Steps" : `What ${name} has done`} empty="Nothing to show yet." onAnswer={() => talk.current?.request()}
        rows={recordRows(thread, entries, { artifacts: state.artifacts, demo: state.demo, now, hob })} />}
      brief={<JobBrief title={source.asked ? "You asked" : "The request"} request={request} error={job?.error}
          facts={[...(label ? [{ words: label }] : []), { words: source.words, to: source.to }, ...(elsewhere ? [{ words: elsewhere.name }] : []), { words: date(job?.created ?? new Date(thread.at).toISOString()) }]}
          links={here ? [{ to: `/bots/${encodeURIComponent(thread.bot)}`, label: `Chat with ${name}` }, { to: `/hobs/${encodeURIComponent(thread.bot)}`, label: `About ${name}` }] : []}
          message={`Message ${name} about this job`} onMessage={() => talk.current?.message()} busy={busy || startingAgain}
          onStop={job && !stopping && (isActiveJob(job) || job.state === "waiting") ? stop : undefined}
          onRetry={over && !restarted ? () => { if (!startingAgain) act(startAgain); } : undefined}
          again={over && restarted ? { to: `/jobs/${encodeURIComponent(restarted.id)}`, words: restarted.number ? `Open HOB-${restarted.number}` : "Open the new job" } : undefined} />}
      more={<>
        {job?.state === "delivered" && <TeachOnce key={job.id} job={job} skillAvailable={!!state.canSaveSkill} />}
        {others.length > 0 && <Card title={`More from ${name}`} foot={<ButtonLink to={`/jobs?hob=${encodeURIComponent(thread.bot)}&time=all`}>All {name}’s jobs</ButtonLink>}>
          <LinkList items={others.slice(0, OTHERS_SHOWN).map(other => ({ key: other.id, label: other.title, note: capital(other.state), to: `/jobs/${encodeURIComponent(other.id)}` }))} />
        </Card>}
      </>} />
  </ScenePage>;
}

const capital = (words: string) => words.charAt(0).toUpperCase() + words.slice(1);
