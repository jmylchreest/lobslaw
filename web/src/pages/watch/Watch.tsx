import { useEffect, useRef, useState, type FormEvent } from "react";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { StartKind } from "../../features/start-kind";
import { useDesk } from "../../frame/DeskProvider";
import { hearthApi } from "../../hearth/model";
import { botName } from "../../hearth/presentation";
import { ScenePage } from "../../templates/scene-page";
import { Button } from "../../ui/button";
import { Disclosure } from "../../ui/disclosure";
import { Inline } from "../../ui/inline";
import { Notice } from "../../ui/notice";
import { Blank, Sentence } from "../../ui/sentence";
import { Surface } from "../../ui/surface";
import { Connection } from "./Connection";
import { blankWatch, sampleWatch, testSentence, watchRequest, type WatchFields } from "./watchFields";

export function Watch() {
  const { state, team, bots, mutate, setMessage } = useDesk();
  const navigate = useNavigate();
  const location = useLocation();
  const [query] = useSearchParams();
  const [fields, setFields] = useState<WatchFields>(() => ({ ...blankWatch, bot: query.get("bot") ?? "" }));
  // Kept with what was asked, so a late answer can't describe newer fields.
  const [tried, setTried] = useState<{ key: string; value?: string; error?: string }>();
  const [error, setError] = useState("");
  const [doing, setDoing] = useState<"test" | "save">();
  const running = useRef(false);
  const live = useRef(true);
  useEffect(() => {
    live.current = true;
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
    setFields(f => ({ ...f, consent: false, ...change }));
    setError("");
  }

  async function run(kind: "test" | "save", action: () => Promise<void>) {
    if (running.current) return;
    running.current = true;
    setDoing(kind);
    setError("");
    try {
      await action();
    } finally {
      running.current = false;
      if (live.current) setDoing(undefined);
    }
  }

  function save(event: FormEvent) {
    event.preventDefault();
    void run("save", async () => {
      try {
        await mutate("monitors", payload);
        setMessage("Monitor saved. The Hearth will check it in the background.");
        if (live.current) navigate("/schedules");
      } catch (error) {
        if (live.current) setError((error as Error).message);
        else setMessage((error as Error).message);
      }
    });
  }

  const test = () => void run("test", async () => {
    setTried(undefined);
    try {
      const { value } = await hearthApi.post<{ value: string }>("test-monitor", payload);
      setTried({ key, value });
    } catch (error) {
      setTried({ key, error: (error as Error).message });
    }
  });

  const match = fields.match;
  return (
    <ScenePage title="Watch for a change" actions={<StartKind current="watch" search={location.search} />}>
      <form onSubmit={save} aria-busy={doing !== undefined || undefined}>
        <Surface foot={<>
          <p role="status">{result?.value !== undefined && testSentence(result.value, match, who)}</p>
          <Inline>
            <Button busy={doing !== undefined} onClick={test}>{doing === "test" ? "Trying…" : result ? "Try again" : "Try it now"}</Button>
            <Button submit tone="primary" busy={doing !== undefined} disabled={!bot}>{doing === "save" ? "Saving…" : "Start watching"}</Button>
          </Inline>
        </>}>
          {state.demo && <Inline><Button onClick={() => set(sampleWatch)}>Fill sample connection</Button></Inline>}
          <Sentence>
            <span>Every</span>
            <Blank label="Minutes between checks" chars={3}>
              {props => <input {...props} type="number" required min={1} max={1440} value={fields.interval} onChange={e => set({ interval: Number(e.target.value) })} />}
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
          <Disclosure summary="Needs a password or a fix?">
            <Connection fields={fields} set={set} sample={!!state.demo} />
          </Disclosure>
          {error && <Notice>{error}</Notice>}
          {result?.error && <Notice>{result.error}</Notice>}
        </Surface>
      </form>
    </ScenePage>
  );
}
