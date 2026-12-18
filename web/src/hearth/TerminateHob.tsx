import { createContext, use, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { useNavigate } from "react-router-dom";
import { api, type Bot, type Group, type InboxItem, type TaskApproval } from "../api";
import { useChatSessions } from "../components/ChatSessions";
import type { Snapshot } from "./model";
import { workshopPortraits } from "./HobPortrait";
import { hobStatus } from "./presentation";
import { TerminationScene } from "./TerminationScene";
import "./styles/terminate.css";

function TerminateIcon() {
  return <svg className="hb-icon" width="19" height="19" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
    <path d="M2 21h20v2H2zM4 2h16v2H4zM5 3h2v18H5zm12 0h2v18h-2zM8 5H16V8L8 12Z"/>
    <path d="M7 17H17V21H14a2 2 0 0 0-4 0H7Z"/><circle cx="12" cy="1.5" r="1.5"/>
  </svg>;
}

type Workshop = {
  bots: Bot[];
  team?: Group;
  state?: Snapshot;
  work: InboxItem[];
  approvals?: TaskApproval[];
  onDeleted: (id: string) => void;
};

const Termination = createContext<{ open: (bot: Bot) => void; team?: Group; hearth: boolean } | null>(null);

function protectedHob(bot: Bot, team?: Group) {
  return bot.is_coordinator || team?.coordinator_bot_id === bot.id;
}

export function TerminateButton({ bot }: { bot: Bot }) {
  const action = use(Termination);
  if (!action || protectedHob(bot, action.team)) return null;
  return <div className="hb-terminate-entry">
    <button type="button" className={action.hearth ? "hb-btn danger" : "btn danger"} aria-haspopup="dialog" onClick={() => action.open(bot)}>
      <TerminateIcon /> Terminate a hob
    </button>
  </div>;
}

// Keep the dialog mounted across navigation away from the deleted hob's chat or profile.
export function TerminationProvider({ children, ...workshop }: Workshop & { children: ReactNode }) {
  const [target, setTarget] = useState<Bot>();
  const action = workshop.state?.demo ? null : { open: setTarget, team: workshop.team, hearth: !!workshop.state };
  const dialog = target && <TerminateDialog {...workshop} bot={target} onClose={() => setTarget(undefined)} />;
  return <Termination value={action}>
    {children}
    {dialog && !workshop.state ? <div className="hb hb-terminate-theme" data-theme="dark">{dialog}</div> : dialog}
  </Termination>;
}

type Props = Workshop & { bot: Bot; onClose: () => void };

function TerminateDialog({ bot, bots, team, state, approvals = [], work, onDeleted, onClose }: Props) {
  const navigate = useNavigate();
  const { sessions } = useChatSessions();
  const dialog = useRef<HTMLDialogElement>(null);
  const closeButton = useRef<HTMLButtonElement>(null);
  const id = useId();
  const name = bot.display_name || bot.id;
  const [phase, setPhase] = useState<"confirm" | "pending" | "done">("confirm");
  const [error, setError] = useState("");
  const [replay, setReplay] = useState(0);
  const pending = phase === "pending";
  const done = phase === "done";
  // Keep the same cast when the roster updates behind the dialog.
  const [cast] = useState(() => {
    const members = bots.filter(other => other.group_id === bot.group_id);
    const slots = workshopPortraits(members);
    return [bot, ...members.filter(other => other.id !== bot.id).slice(0, 2)].map(member => slots.get(member.id) ?? 0);
  });
  const scheduled = state?.schedules?.some(s => s.bot === bot.id && !s.completed && !s.paused)
    || state?.monitors?.some(m => m.bot === bot.id && !m.paused);
  const status = hobStatus(bot, state, approvals, sessions, work);
  const current = bots.find(member => member.id === bot.id);
  const changed = !current || protectedHob(current, team) ||
    current.display_name !== bot.display_name || current.group_id !== bot.group_id || !!state?.demo;

  useEffect(() => {
    const element = dialog.current!;
    element.showModal();
    return () => element.close();
  }, []);

  useEffect(() => {
    if (done || error) closeButton.current?.focus();
  }, [done, error]);

  async function terminate() {
    if (phase !== "confirm" || changed) return;
    setError("");
    setPhase("pending");
    try {
      await api.deleteBot(bot.id);
    } catch (e) {
      setPhase("confirm");
      setError((e as Error).message || "Could not confirm termination. Refresh the team and try again.");
      return;
    }
    setPhase("done");
    onDeleted(bot.id);
    navigate(state ? "/hobs" : "/", { replace: true });
  }

  function close() {
    if (pending) return;
    dialog.current?.close();
    onClose();
    if (done) document.getElementById(state ? "hearth-main" : "main")?.focus();
  }

  return <dialog ref={dialog} className="hb-terminate" aria-labelledby={id} aria-describedby={id + "-detail"}
    onCancel={event => { event.preventDefault(); close(); }}
    onKeyDown={event => event.stopPropagation()}>
    <TerminationScene key={replay} cast={cast} done={done} />
    <div className="hb-terminate-copy">
      <div aria-live="polite">
        <h2 id={id}>{done ? <><bdi>{name}</bdi> has been terminated.</> : <>Terminate <bdi>{name}</bdi>?</>}</h2>
        <div id={id + "-detail"}>
          {done ? <p key={replay} className="hb-verdict">{cast.length > 2 ? "The other hobs saw what you did." : cast.length === 2 ? "The other hob saw what you did." : "Only the hat remains."}</p> : <>
            <p>This permanently removes <bdi>{name}</bdi> from <bdi>{team?.name || "your team"}</bdi>. Past records stay.
              The ID <code>{bot.id}</code> can’t be reused. This can’t be undone.</p>
            {(status === "Working" || status === "Needs you") && <p>This hob has unfinished work. Termination won’t reassign it.</p>}
            {scheduled && <p>Active schedules or monitors still point to this hob. Review them in Schedules first.</p>}
          </>}
        </div>
      </div>
      {!done && (changed || error) && <p role="alert">{changed ? "This hob has changed or is no longer available. Check the team again." : error}</p>}
      <div className="hb-actions">
        <button type="button" ref={closeButton} className={done ? "hb-btn primary" : "hb-btn"} disabled={pending} onClick={close}>
          {done ? "Done" : "Cancel"}
        </button>
        {done ? <button type="button" className="hb-btn hb-replay" onClick={() => setReplay(n => n + 1)}>Replay</button>
          : <button type="button" className="hb-btn hb-terminate-confirm" disabled={pending || changed} onClick={terminate}>
            <TerminateIcon /><span>{pending ? "Terminating…" : <>Terminate <bdi>{name}</bdi></>}</span>
          </button>}
      </div>
    </div>
  </dialog>;
}
