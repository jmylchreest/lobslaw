import { useEffect, useRef, useState, type FormEvent } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { StartKind } from "../../features/start-kind";
import { useDesk } from "../../frame/DeskProvider";
import { hearthApi, type Snapshot } from "../../hearth/model";
import { botName } from "../../hearth/presentation";
import { saveOnce } from "../../hearth/sent";
import { keptWatch, openingWatch, sampleWatch, sectionFilled, testSentence, watchRequest, type WatchFields } from "../../hearth/watchFields";
import { inTime } from "../../lib/inTime";
import { ScenePage } from "../../templates/scene-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Disclosure } from "../../ui/disclosure";
import { Notice } from "../../ui/notice";
import { Blank, Sentence } from "../../ui/sentence";
import { Surface } from "../../ui/surface";
import { Toolbar } from "../../ui/toolbar";
import { Connection } from "./Connection";

const SAVED = "Watch saved. It is checked in the background.";

export function Watch() {
  const { state, team, bots, mutate, reload, setMessage, watchForm } = useDesk();
  const { memory, sending, setSending, round } = watchForm;
  const navigate = useNavigate();
  const [query] = useSearchParams();
  const [opening] = useState(() => openingWatch(memory, state.monitors, query.get("bot")));
  const [fields, setFields] = useState(opening.draft);
  // A key typed before leaving has to be typed again.
  const [secretGone, setSecretGone] = useState(opening.secret);
  // Kept with what was asked, so a late answer can't describe newer fields.
  const [tried, setTried] = useState<{ key: string; value?: string; error?: string }>();
  const [error, setError] = useState("");
  const [testing, setTesting] = useState(false);
  const running = useRef(false);
  const live = useRef(true);
  // An earlier try was saved with other settings.
  const [changed, setChanged] = useState(false);
  const [shown, setShown] = useState(round);
  // A save that finished while away clears this page too.
  if (shown !== round) {
    setShown(round);
    setFields(memory.draft);
    setSecretGone(false);
    setError("");
    setChanged(false);
  }
  useEffect(() => {
    live.current = true;
    memory.draft = opening.draft;
    memory.secret = opening.secret;
    if (opening.saved) {
      delete memory.save;
      delete memory.unsure;
      setMessage(SAVED);
    }
    // The link's hob is read once, so Back keeps a later choice.
    if (query.has("bot")) navigate("/schedules/monitor", { replace: true });
    return () => { live.current = false; };
  }, []);

  const hobs = bots.filter(b => b.enabled);
  const bot = hobs.some(b => b.id === fields.bot) ? fields.bot : hobs[0]?.id ?? "";
  const payload = watchRequest({ ...fields, bot }, team?.id);
  const key = JSON.stringify(payload);
  const result = tried?.key === key ? tried : undefined;
  const who = bot ? botName(bots, bot) : "your hob";

  // Any change takes back the consent to the exact fix.
  function set(change: Partial<WatchFields>) {
    if (sending) return;
    const next = { ...fields, consent: false, ...change };
    setFields(next);
    memory.draft = keptWatch(next);
    const gone = secretGone && !next.key && !next.identifier;
    memory.secret = gone || !!(next.key || next.identifier);
    setSecretGone(gone);
    setError("");
    setChanged(false);
  }

  function save(event: FormEvent) {
    event.preventDefault();
    if (running.current || sending) return;
    running.current = true;
    const sent = memory.draft;
    if (!memory.save) memory.sent = sent;
    setSending(true);
    setError("");
    setChanged(false);
    void saveOnce(memory, {
      list: "monitors",
      read: async () => {
        const now = await hearthApi.get<Snapshot>("", inTime());
        await reload();
        return now;
      },
      send: request => mutate("monitors", { ...payload, request }, inTime()),
      press: "Start watching",
    }).then(saved => {
      if (saved === "changed") {
        if (live.current) setChanged(true);
        else setMessage("Your earlier try was saved with other settings.");
        return;
      }
      setMessage(SAVED);
      if (live.current) navigate("/schedules");
      watchForm.clear(sent);
    }, (error: Error) => {
      if (live.current) setError(error.message);
      else setMessage(error.message);
    }).finally(() => {
      running.current = false;
      setSending(false);
    });
  }

  async function test() {
    if (running.current || sending) return;
    running.current = true;
    setTesting(true);
    setTried(undefined);
    setError("");
    try {
      const { value } = await hearthApi.post<{ value: string }>("test-monitor", payload);
      setTried({ key, value });
    } catch (error) {
      setTried({ key, error: (error as Error).message });
    } finally {
      running.current = false;
      setTesting(false);
    }
  }

  const match = fields.match, busy = testing || sending;
  return (
    <ScenePage title="Watch for a change" actions={<StartKind current="watch" />}>
      <form onSubmit={save} aria-busy={busy || undefined}>
        <Surface foot={<>
          <p role="status">{result?.value !== undefined && testSentence(result.value, match, who)}</p>
          <Toolbar>
            <Button busy={busy} onClick={() => void test()}>{testing ? "Trying…" : result ? "Try again" : "Try it now"}</Button>
            <Button submit tone="primary" busy={busy} disabled={!bot}>{sending ? "Saving…" : "Start watching"}</Button>
          </Toolbar>
        </>}>
          {state.demo && <Toolbar><Button onClick={() => set(sampleWatch)}>Fill sample connection</Button></Toolbar>}
          <Sentence>
            <span>Every</span>
            <Blank label="Minutes between checks" chars={3}>
              {props => <input {...props} type="number" required min={1} max={1440} value={fields.interval} onChange={e => set({ interval: e.target.value })} />}
            </Blank>
            <span>minutes, look at</span>
            <Blank label="Address to read" chars={26}>
              {props => <input {...props} required placeholder="https://service.example/api/status" value={fields.url} onChange={e => set({ url: e.target.value })} />}
            </Blank>
            <span>and when</span>
            <Blank label="JSON field to watch" chars={8}>
              {props => <input {...props} required value={fields.field} onChange={e => set({ field: e.target.value })} />}
            </Blank>
            <span>changes to</span>
            <Blank label="Value to wait for (optional)" chars={14}>
              {props => <input {...props} placeholder="anything new" value={match} onChange={e => set({ match: e.target.value })} />}
            </Blank>
            <span>ask</span>
            <Blank label="Hob" chars={8}>
              {props => (
                <select id={props.id} value={bot} onChange={e => set({ bot: e.target.value })}>
                  {hobs.map(b => <option key={b.id} value={b.id}>{botName(bots, b.id)}</option>)}
                </select>
              )}
            </Blank>
            <span>{fields.fix ? "to apply the fix." : fields.investigation.trim() ? "to look into it." : "to tell you."}</span>
            <span>Call this watch</span>
            <Blank label="Name for this watch" chars={18}>
              {props => <input {...props} required maxLength={160} placeholder="Status page" value={fields.name} onChange={e => set({ name: e.target.value })} />}
            </Blank>
          </Sentence>
          {!state.demo && <p>Allowed API hosts: {state.hosts?.join(", ") || "none configured"}</p>}
          <Disclosure summary="Needs a password or a fix?" reveal={secretGone ? "key" : sectionFilled(fields) ? error || result?.error : undefined}>
            <Connection fields={fields} set={set} sample={!!state.demo} />
          </Disclosure>
          {secretGone && <Notice standing>The key isn't kept when you leave this page. Enter it again if this watch needs one.</Notice>}
          {error && <Notice>{error}</Notice>}
          {result?.error && <Notice>{result.error}</Notice>}
          {changed && (
            <Notice action={<ButtonLink to="/schedules">Open Schedules</ButtonLink>}>
              Your earlier try was saved with other settings. Start watching again to add these too.
            </Notice>
          )}
        </Surface>
      </form>
    </ScenePage>
  );
}
