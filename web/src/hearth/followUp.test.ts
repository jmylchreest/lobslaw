import { describe, expect, it } from "vitest";
import { ApiError } from "../api";
import { kept } from "../lib/kept";
import { attemptFor, noFollowUp, sendFollowUp, settleStarted, type FollowUp } from "./followUp";
import type { Job, Snapshot } from "./model";

const lose = () => Promise.reject(new TypeError("Failed to fetch"));
const refuse = (status: number, message: string) => () => Promise.reject(new ApiError(status, message));

function setup(text = "Check the totals", target = "cedar") {
  const form = kept<FollowUp>({ ...noFollowUp, text, target }), sent: Record<string, unknown>[] = [];
  const now = (jobs: Partial<Job>[] = [], followsOnce = true) => async () => ({ jobs, followsOnce }) as Snapshot;
  const run = (answer: () => Promise<unknown>, { read = now(), once = true, version = 1, shows = () => version as number | undefined } = {}) => sendFollowUp(form, {
    version, once, read, shows, post: async body => { sent.push(body as Record<string, unknown>); return await answer() as { job?: Job }; },
  });
  const said = (version = 1) => attemptFor(form.get(), version)?.said;
  return { form, sent, run, now, said };
}
const started = async () => ({ saved: true, job: { number: 7 } });

describe("sendFollowUp", () => {
  it("adds nothing once the job has shown and been told", async () => {
    const { form, sent, run } = setup();
    await run(lose, { read: lose });
    const jobs = [{ request: sent[0].request, number: 3 }] as Job[];
    const again = async () => { expect(settleStarted(form, jobs)).toBe("Your request has started as HOB-3."); return lose(); };
    expect(await run(again, { read: lose })).toBeUndefined();
    expect(form.get().attempts).toEqual({});
  });

  it("repeats a lost follow-up under the same request, then forgets it", async () => {
    const { form, sent, run, said } = setup();
    expect(await run(lose)).toBeUndefined();
    expect(said()).toBe("No reply, so it may have started. Pressing Hand off again is safe.");
    expect(form.get()).toMatchObject({ text: "Check the totals", sending: false });
    form.set(now => ({ ...now, text: "Check the totals " }));
    expect(await run(started)).toBe("Your request has started as HOB-7.");
    expect(sent[1]).toEqual(sent[0]);
    expect(form.get()).toMatchObject({ text: "", attempts: {} });
    form.set(now => ({ ...now, text: "Check the totals" }));
    expect(await run(started)).toBe("Handoff queued.");
    expect(sent[2].request).not.toBe(sent[0].request);
  });

  it("knows a follow-up started when its job shows, whatever the reply", async () => {
    for (const answer of [lose, refuse(400, "The store gave no answer")]) {
      const { form, run, sent } = setup("Add a step", "");
      expect(await run(answer, { read: async () => ({ jobs: [{ request: sent[0].request }], followsOnce: true }) as Snapshot })).toBe("Revision queued. It will appear in Files.");
      expect(form.get()).toMatchObject({ text: "", attempts: {} });
    }
  });

  it("keeps a refused follow-up and says why", async () => {
    const { form, run, said } = setup();
    expect(await run(refuse(409, "the record changed"))).toBe("the record changed");
    expect([said(), form.get().text]).toEqual([undefined, "Check the totals"]);
  });

  it("doesn't let a refused repeat settle a try whose reply was lost", async () => {
    const { run, said, sent } = setup();
    await run(lose);
    expect(await run(refuse(400, "the selected hob is not available"))).toBeUndefined();
    expect(said()).toBe("Your earlier try may have started, so check Jobs first. This one was refused: the selected hob is not available.");
    await run(started);
    expect(sent[2].request).toBe(sent[0].request);
  });

  it("gives other words, hobs and versions their own request", async () => {
    const { form, run, said, sent } = setup();
    await run(lose);
    await run(lose, { version: 2 });
    form.set(now => ({ ...now, target: "fern" }));
    expect(said()).toBeUndefined();
    await run(lose);
    form.set(now => ({ ...now, target: "cedar", text: "Check the dates" }));
    await run(lose);
    expect(new Set(sent.map(body => body.request)).size).toBe(4);
  });

  it("sends an older server no request, and promises nothing", async () => {
    const { run, said, sent, now } = setup();
    await run(lose, { once: false, read: now([], false) });
    expect(sent[0]).toEqual({ action: "handoff", version: 1, text: "Check the totals", bot: "cedar" });
    expect(said()).toBe("No reply, so it may have started. Check Jobs before pressing Hand off again.");
  });

  it("never repeats without the request once a try with it was lost", async () => {
    const { run, said, sent, now } = setup();
    await run(lose);
    await run(refuse(400, "invalid or oversized request"), { once: false, read: now([], false) });
    expect(sent[1].request).toBe(sent[0].request);
    expect(said()).toBe("Your earlier try may have started, so check Jobs first. This one was refused: an older node answered.");
    await run(refuse(400, "invalid or oversized request"), { once: false, read: now([], false) });
    expect(sent[2].request).toBe(sent[0].request);
    await run(started);
    expect(sent[3].request).toBe(sent[0].request);
  });

  it("says when a node put back a version refused the request itself", async () => {
    const { run, now } = setup();
    expect(await run(refuse(400, "invalid or oversized request"), { read: now([], false) })).toBe("Not sent, because an older node answered. Press Hand off again.");
  });

  it("knows an older node's refusal even when a newer one answers the read", async () => {
    const { run, said } = setup();
    expect(await run(refuse(400, "invalid or oversized request"))).toBe("Not sent, because an older node answered. Press Hand off again.");
    await run(lose);
    await run(refuse(400, "invalid or oversized request"));
    expect(said()).toContain("This one was refused: an older node answered.");
  });

  it("never calls a repeat safe once a try went without its request", async () => {
    const { run, said } = setup();
    await run(lose, { once: false });
    await run(lose);
    expect(said()).toBe("No reply, so it may have started. Check Jobs before pressing Hand off again.");
    await run(refuse(409, "the record changed"));
    await run(lose);
    expect(said()).toContain("Check Jobs before");
  });

  it("names a lost follow-up aloud when its note is out of sight", async () => {
    const aloud = "No clear answer to “Check the totals”, so check Jobs before sending it again.";
    for (const away of ["words", "hob", "version", "page"]) {
      const { form, run, said } = setup();
      const shows = () => away === "version" ? 2 : away === "page" ? undefined : 1;
      const edited = (answer: () => Promise<unknown>) => () => {
        if (away === "words") form.set(now => ({ ...now, text: "Second thought" }));
        if (away === "hob") form.set(now => ({ ...now, target: "fern" }));
        return answer();
      };
      const back = () => form.set(now => ({ ...now, text: "Check the totals", target: "cedar" }));
      expect(await run(edited(lose), { shows }), away).toBe(aloud);
      back();
      expect(said()).toContain("Pressing Hand off again is safe.");
      expect(await run(edited(refuse(400, "the hob is away")), { shows }), away).toBe(`${aloud} The last try was refused: the hob is away.`);
      back();
      expect(said()).toContain("This one was refused: the hob is away.");
    }
  });

  it("names a refused follow-up whose words have gone, shortened", async () => {
    const { form, run } = setup(`${"Check every total twice. ".repeat(4)}`);
    const said = await run(() => { form.set(now => ({ ...now, text: "Second thought" })); return refuse(409, "the hob is away")(); });
    expect(said).toBe("“Check every total twice. Check every total twice.…” was refused: the hob is away.");
  });

  it("keeps anything typed while it was sent", async () => {
    const { form, run } = setup();
    await run(async () => { form.set(now => ({ ...now, text: "Typed since" })); return started(); });
    expect(form.get()).toMatchObject({ text: "Typed since", sending: false });
  });
});

it("names every lost follow-up found at once", async () => {
  const { form, run, sent } = setup();
  await run(lose);
  await run(lose, { version: 2 });
  const jobs = sent.map(({ request }, i) => ({ request, number: i + 3 })) as Job[];
  expect(settleStarted(form, jobs)).toBe("Your request has started as HOB-3. Your request has started as HOB-4.");
});

it("settles a lost follow-up once its job shows, and only then", async () => {
  const { form, run, sent } = setup();
  await run(lose);
  expect(settleStarted(form, [{ request: "another" }] as Job[])).toBeUndefined();
  expect(form.get().text).toBe("Check the totals");
  expect(settleStarted(form, [{ request: sent[0].request, number: 9 }] as Job[])).toBe("Your request has started as HOB-9.");
  expect(form.get()).toMatchObject({ text: "", attempts: {} });
});
