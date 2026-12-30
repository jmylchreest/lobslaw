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
import { hobStarters } from "../../hearth/hobStarters";
import { botName, inboxSummary, isSampleRequest } from "../../hearth/presentation";
import { usePhoneLayout } from "../../hearth/WorkspaceHeader";
import { homeRequests } from "../../lib/homeRequests";
import { homeWords } from "../../lib/homeWords";
import { laterRows, newForYou, underway } from "../../lib/today";
import { ScenePage } from "../../templates/scene-page";
import { AskBox } from "../../ui/ask-box";
import { ButtonLink } from "../../ui/button-link";
import { Card } from "../../ui/card";
import { KeepFocus } from "../../ui/keep-focus";
import { LinkList } from "../../ui/link-list";
import { useToday } from "./useToday";

const COUNTS = ["no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"];
/** Requests in the row, beside Running and the day. */
const ROW = 2;
const firstStarters = ["Daily Brief", "Researcher", "Report Writer"].map(name => hobStarters.find(starter => starter.name === name)!);

export function Home() {
  const { user, team, bots } = useDesk();
  // Until the session answers, an empty roster means nothing.
  if (user && !bots.length) return <ScenePage title="The house is ready." intro="Move your first hob in. You can add more whenever you like."
    actions={<ButtonLink to="/bots/new">See all {COUNTS[hobStarters.length] ?? String(hobStarters.length)}</ButtonLink>}>
    {firstStarters.map((starter, index) => <StarterCard key={starter.name} name={starter.name} description={starter.description} slot={index} primary={!index} />)}
  </ScenePage>;
  // Another reader or workshop starts again.
  return <HomeDay key={JSON.stringify([user, team?.id])} />;
}

export function HomeDay() {
  const { state, team, bots, coordinator } = useDesk();
  const { sessions, draft } = useChatSessions();
  const navigate = useNavigate();
  const phone = usePhoneLayout();
  const today = useToday();
  // The request a phone shows, once Later has moved on.
  const [shownKey, setShownKey] = useState<string>();

  const inbox = inboxSummary(state, team?.id, bots, today.approvals, sessions);
  const requests = homeRequests(inbox, today.approvals, Object.fromEntries(bots.map(bot => [bot.id, sessions[bot.id]?.ask?.reason])), state.demo);
  const at = Math.max(0, requests.findIndex(request => request.key === shownKey));
  const cards = phone ? requests.slice(at, at + 1) : requests.slice(0, ROW);
  const jobs = underway(state, team?.id, coordinator?.id ?? "", bots.map(bot => bot.id), today.activity, today.approvals);
  const later = laterRows(state, team?.id, today.calendar.agenda, today.now, today.zone);
  const fresh = newForYou(state, team?.id, today.now);
  const words = homeWords({
    needs: requests.length, running: jobs.length, due: later.runsToday, hour: new Date(today.now).getHours(),
    checking: today.firstCheck, partial: !!today.note,
  });
  const lead = coordinator?.id;

  function ask(text: string) {
    if (!lead) return;
    // Added to the draft, so nothing already typed there is lost.
    const before = sessions[lead]?.draft;
    if (text) draft(lead, before ? `${before}\n${text}` : text);
    navigate(`/bots/${encodeURIComponent(lead)}`);
    const main = document.getElementById("hearth-main");
    focusComposer(main, main);
  }

  // The approvals list holds only real task requests.
  const listed = requests.slice(cards.length).every(request => request.approval && !isSampleRequest(request.job, state.demo));
  const requestCards = cards.map(request => <RequestCard key={request.key} bot={request.bot} name={botName(bots, request.bot)}
    job={request.job} approval={request.approval} question={request.question} demo={state.demo}
    focusLater={phone && request.key === shownKey}
    onLater={phone && requests.length > 1 ? () => setShownKey(requests[(at + 1) % requests.length].key) : undefined} />);
  const others = <>
    {requests.length < ROW && <Card title={fresh.title}
      foot={<Link to={fresh.unread ? "/artifacts?show=unread" : "/artifacts"}>{fresh.unread ? "All unread" : "All files"}</Link>}>
      {fresh.items.length ? <LinkList items={fresh.items} /> : <p>Nothing new.</p>}
    </Card>}
    <RunningCard jobs={jobs} />
    <AgendaCard title={later.title} rows={later.rows} agenda={today.calendar.agenda} loading={today.calendar.loading} failed={today.calendar.failed}
      moreEvents={later.moreEvents} noSchedules={!state.schedules?.some(schedule => !team || schedule.team === team.id)} onRetry={today.calendar.retry} />
  </>;

  return <ScenePage title={words.title} intro={words.intro} note={today.note} actions={<CatchUp said={today.said} onCheck={today.check} />}
    more={requests.length > cards.length && !phone && <Link to={listed ? "/approvals" : "/threads"}>See all {requests.length} requests</Link>}>
    <KeepFocus>
      {requestCards}
      {phone && lead && <AskBox label={`Message ${botName(bots, lead)}`} placeholder="Ask for anything" send="Open in chat" onSend={ask} />}
      {others}
    </KeepFocus>
  </ScenePage>;
}
