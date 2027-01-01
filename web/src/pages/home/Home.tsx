import { PendingDecisions, usePendingDecisions } from "../../features/pending-decisions";
import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { useChatSessions } from "../../components/ChatSessions";
import { AgendaCard } from "../../features/agenda-card";
import { CatchUp } from "../../features/catch-up";
import { focusComposer } from "../../features/chat-panel";
import { RequestCard } from "../../features/request-card";
import { RunningCard } from "../../features/running-card";
import { StarterCard } from "../../features/starter-card";
import { useDesk } from "../../frame/DeskProvider";
import { hobStarters } from "../../lib/hobStarters";
import { botName, chatPath, isSampleRequest } from "../../lib/presentation";
import { usePhoneLayout } from "../../frame/WorkspaceHeader";
import { homeWords } from "../../lib/homeWords";
import { standing } from "../../lib/standing";
import { hourIn, laterRows, newForYou } from "../../lib/today";
import { ScenePage } from "../../templates/scene-page";
import { Notice } from "../../ui/notice";
import { AskBox } from "../../ui/ask-box";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Card } from "../../ui/card";
import { KeepFocus } from "../../ui/keep-focus";
import { LinkList } from "../../ui/link-list";
import { numberWord } from "../../lib/words";
import { useChecked, useToday } from "./useToday";

/** Requests in the row, beside Running and the day. */
const ROW = 2;
const firstStarters = ["Daily Brief", "Researcher", "Report Writer"].map(name => hobStarters.find(starter => starter.name === name)!);

export function Home() {
  const { user, team, bots } = useDesk();
  // Until the session answers, an empty roster means nothing.
  if (user && !bots.length) return <ScenePage title="The house is ready." intro="Move your first hob in. You can add more whenever you like."
    actions={<ButtonLink to="/bots/new">See all {numberWord(hobStarters.length)}</ButtonLink>}>
    {firstStarters.map((starter, index) => <StarterCard key={starter.name} name={starter.name} description={starter.description} slot={index} primary={!index} />)}
  </ScenePage>;
  // Another reader or workshop starts again.
  return <HomeDay key={JSON.stringify([user, team?.id])} />;
}

export function HomeDay() {
  const { state, team, bots, coordinator, taskRecords, work, read } = useDesk();
  const { sessions, draft } = useChatSessions();
  const navigate = useNavigate();
  const phone = usePhoneLayout();
  const today = useToday();
  // The request a phone shows, once Later has moved on.
  const [shownKey, setShownKey] = useState<string>();

  const lead = coordinator?.id;
  const { requests: allRequests, questions, running, needsKnown, hobsKnown, runningKnown, checking, notes } =
    standing({ state, team: team?.id, bots, lead, approvals: taskRecords, activity: work, sessions, read });
  const [whole, setWhole] = useState(false);
  const decisions = usePendingDecisions();
  const prompts = decisions.prompts;
  const requests = allRequests.filter(request => request.question === undefined || !decisions.loaded || decisions.failed || prompts.length === 0);
  const at = Math.max(0, requests.findIndex(request => request.key === shownKey));
  const cards = phone ? requests.slice(at, at + 1) : whole ? requests : requests.slice(0, ROW);
  const later = laterRows(state, team?.id, today.calendar.agenda, today.now, today.zone);
  const fresh = newForYou(state, team?.id, today.now);
  const { agenda, failed } = today.calendar;
  const words = homeWords({
    needs: requests.length + prompts.length, questions: Math.max(0, questions - (allRequests.length - requests.length)), running: running.length, due: later.due, hour: hourIn(today.now, today.zone),
    needsKnown: needsKnown && decisions.loaded && !decisions.failed, hobsKnown, runningKnown, checking: checking || !decisions.loaded,
    dayKnown: !failed && !!agenda && (agenda.complete || agenda.reason === "not_configured" || agenda.reason === "no_calendars"),
  });
  const catchUp = useChecked(needsKnown && runningKnown, checking, today.check);

  function ask(text: string) {
    if (!lead) return;
    // Added to the draft, so nothing already typed there is lost.
    const before = sessions[lead]?.draft;
    if (text) draft(lead, before ? `${before}\n${text}` : text);
    navigate(chatPath(lead));
    const main = document.getElementById("hearth-main");
    focusComposer(main, main);
  }

  // The approvals list holds only real task requests.
  const listed = requests.every(request => request.approval && !isSampleRequest(request.job, state.demo));
  const requestCards = cards.map(request => <RequestCard key={request.key} bot={request.bot} name={botName(bots, request.bot)}
    job={request.job} approval={request.approval} question={request.question} demo={state.demo}
    focusLater={phone && request.key === shownKey}
    onLater={phone && requests.length > 1 ? () => setShownKey(requests[(at + 1) % requests.length].key) : undefined} />);
  const others = <>
    {requests.length < ROW && <Card title={fresh.title}
      foot={<Link to={fresh.unread ? "/artifacts?show=unread" : "/artifacts"}>{fresh.unread ? "All unread" : "All files"}</Link>}>
      {fresh.items.length ? <LinkList items={fresh.items} /> : <p>{read.workspace ? "Nothing new." : "Couldn’t check for new work."}</p>}
    </Card>}
    <RunningCard jobs={running} empty={runningKnown ? undefined : checking ? "Checking…" : "Couldn’t check what is running."} />
    <AgendaCard title={later.title} rows={later.rows} agenda={today.calendar.agenda} loading={today.calendar.loading} failed={today.calendar.failed}
      moreEvents={later.moreEvents} noSchedules={!state.schedules?.some(schedule => !team || schedule.team === team.id)} onRetry={today.calendar.retry} />
  </>;

  return <ScenePage title={words.title} intro={words.intro} note={notes.join(" ") || undefined}
    actions={<CatchUp said={catchUp.said} onCheck={catchUp.check} />}
    more={requests.length > ROW && !phone && (listed ? <Link to="/approvals">See all {requests.length} requests</Link>
      : <Button onClick={() => setWhole(!whole)}>{whole ? "Show fewer requests" : `See all ${requests.length} requests`}</Button>)}>
    <KeepFocus>
      {decisions.deliveryFailed && <Notice title="Telegram could not receive a task approval.">Open the Telegram bot and press Start. You can still answer the request here.</Notice>}
      <PendingDecisions prompts={prompts} names={new Map(bots.map(bot => [bot.id, bot.display_name || bot.id]))} />
      {decisions.failed && <p>Couldn’t check chat approvals. Check Requests again before assuming nothing is waiting.</p>}
      {requestCards}
      {phone && lead && <AskBox label={`Message ${botName(bots, lead)}`} placeholder="Ask for anything" send="Open in chat" onSend={ask} />}
      {others}
    </KeepFocus>
  </ScenePage>;
}
