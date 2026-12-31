import { useRef, useState } from "react";
import { useParams } from "react-router-dom";
import { useChatSessions } from "../../components/ChatSessions";
import { JobBoard } from "../../features/job-board";
import { JobBrief } from "../../features/job-brief";
import { JobConversation, type JobConversationHandle } from "../../features/job-conversation";
import { JobRecord } from "../../features/job-record";
import { useDesk } from "../../frame/DeskProvider";
import { ALL_JOBS_PATH, jobThreads, threadLabel, type JobThread } from "../../hearth/jobThreads";
import { date } from "../../hearth/model";
import { botName, isActiveJob } from "../../hearth/presentation";
import { TeachOnce } from "../../hearth/TeachOnce";
import { usePhoneLayout } from "../../hearth/WorkspaceHeader";
import { personName } from "../../hearth/WorkspaceIdentity";
import { jobIntro, jobSource, recordRows, threadEntries } from "../../lib/jobView";
import { ScenePage } from "../../templates/scene-page";
import { ButtonLink } from "../../ui/button-link";
import { Card } from "../../ui/card";
import { LinkList } from "../../ui/link-list";

const OTHERS_SHOWN = 5;

/** One job, whether its address names the job or its thread. */
export function Job() {
  const { jobId, threadId } = useParams();
  const id = jobId ?? threadId;
  const { state, threads, user } = useDesk();
  // Alerts can name a job from another workshop, which the threads leave out.
  const thread = threads.find(t => t.id === id)
    ?? jobThreads({ jobs: (state.jobs ?? []).filter(job => job.id === id), live: [], deliveries: state.deliveries ?? [] })[0];
  if (thread) return <JobView key={thread.id} thread={thread} />;
  if (!user) return <ScenePage title="Opening the job…">{null}</ScenePage>;
  return <ScenePage title="Job not found" intro="This job isn’t in the workshop now." actions={<ButtonLink to={ALL_JOBS_PATH}>All jobs</ButtonLink>}>{null}</ScenePage>;
}

export function JobView({ thread }: { thread: JobThread }) {
  const { state, bots, user, coordinator, taskRecords, mutate, setMessage } = useDesk();
  const { sessions } = useChatSessions();
  const phone = usePhoneLayout();
  const talk = useRef<JobConversationHandle>(null);
  const [busy, setBusy] = useState(false);
  const acting = useRef(false);
  const { job } = thread;
  const name = botName(bots, thread.bot);
  const hob = (bot: string) => botName(bots, bot);
  const sources = { deliveries: state.deliveries ?? [], artifacts: state.artifacts, progress: state.progress, approvals: taskRecords, demo: state.demo };
  const entries = threadEntries(thread, sources, sessions[thread.bot]?.messages ?? []);
  const request = entries.find(entry => entry.kind === "request")?.text;
  const source = jobSource(job, { jobs: state.jobs ?? [], artifacts: state.artifacts ?? [], lead: coordinator?.id });
  const label = threadLabel(thread);
  const others = job ? (state.jobs ?? []).filter(other => other.bot === job.bot && other.id !== job.id).reverse() : [];

  function act(action: "cancel" | "retry") {
    if (acting.current) return;
    acting.current = true;
    setBusy(true);
    void mutate(`jobs/${encodeURIComponent(job!.id)}`, { action })
      .then(() => { if (action === "retry") setMessage("Started again as a new job."); })
      .catch((error: Error) => setMessage(error.message))
      .finally(() => { acting.current = false; setBusy(false); });
  }
  const stop = () => { if (window.confirm("Stop this job? Work already performed cannot be undone.")) act("cancel"); };

  return <ScenePage title={thread.title} intro={jobIntro(thread, name, state.progress)}>
    <JobBoard stacked={phone}
      talk={<JobConversation ref={talk} thread={thread} name={name} you={personName(user) || "You"} lead={coordinator?.id} botName={hob} {...sources} />}
      record={<JobRecord title={thread.live ? "Steps" : `What ${name} has done`} empty="Nothing to show yet."
        rows={recordRows(thread, entries, { artifacts: state.artifacts, demo: state.demo, hob })} />}
      brief={<JobBrief title={source.asked ? "You asked" : "The request"} request={request} error={job?.error}
          facts={[...(label ? [{ words: label }] : []), { words: source.words, to: source.to }, { words: date(job?.created ?? new Date(thread.at).toISOString()) }]}
          links={[{ to: `/bots/${encodeURIComponent(thread.bot)}`, label: `Chat with ${name}` }, { to: `/hobs/${encodeURIComponent(thread.bot)}`, label: `About ${name}` }]}
          message={`Message ${name} about this job`} onMessage={() => talk.current?.message()} busy={busy}
          onStop={job && (isActiveJob(job) || job.state === "waiting") ? stop : undefined}
          onRetry={job && ["failed", "cancelled", "denied"].includes(job.state) ? () => act("retry") : undefined} />}
      more={<>
        {job?.state === "delivered" && <TeachOnce key={job.id} job={job} skillAvailable={!!state.canSaveSkill} />}
        {others.length > 0 && <Card title={`More from ${name}`} foot={<ButtonLink to={`/jobs?hob=${encodeURIComponent(thread.bot)}&time=all`}>All {name}’s jobs</ButtonLink>}>
          <LinkList items={others.slice(0, OTHERS_SHOWN).map(other => ({ key: other.id, label: other.title, to: `/jobs/${encodeURIComponent(other.id)}` }))} />
        </Card>}
      </>} />
  </ScenePage>;
}
