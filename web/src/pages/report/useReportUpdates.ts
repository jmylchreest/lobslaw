import { useActionState, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type FormEvent } from "react";
import { useAsyncAction } from "../../components/ui";
import { useDesk } from "../../frame/DeskProvider";
import { attemptFor, sendFollowUp, settleStarted } from "../../lib/followUp";
import { hearthApi, type Artifact, type Job, type Snapshot, type Version } from "../../lib/model";
import { replyLost } from "../../lib/sent";
import { inTime } from "../../lib/inTime";
import { useOpenPage } from "../../lib/openPage";

/** What to say of a change, and how to tell it landed. */
interface Change { done: string; unsure: string; landed: (now: Artifact) => boolean }

/** Every change to a report, one at a time. */
export function useReportUpdates(artifactId: string, artifact: Artifact | undefined, version: Version | undefined, formShown: boolean, onFollowedUp?: () => void) {
  const { state, mutate, reload, setMessage, keptFollowUp } = useDesk();
  const form = keptFollowUp(artifactId);
  const followUpForm = useSyncExternalStore(form.subscribe, form.get, form.get);
  const { text, target, sending = false } = followUpForm;
  const [account, setAccount] = useState("");
  const running = useRef(false);
  const open = useOpenPage();
  const onForm = formShown ? version?.number : undefined;
  const formVersion = useRef(onForm);
  useLayoutEffect(() => { formVersion.current = onForm; }, [onForm]);
  const { pending: updating, run } = useAsyncAction();
  const [refused, followUp, followingUp] = useActionState(async () => {
    try {
      if (!artifact || !version) return;
      const submitted = form.get();
      const said = await sendFollowUp(form, { version: version.number, once: !!state.followsOnce, shows: () => open() ? formVersion.current : undefined, post, read });
      const unsettled = attemptFor({ ...submitted, attempts: form.get().attempts }, version.number);
      if (!unsettled) {
        if (said) setMessage(said);
        if (open() && formVersion.current === version.number) onFollowedUp?.();
      } else if (formVersion.current === version.number) {
        return { text: submitted.text, target: submitted.target, version: version.number, said };
      } else if (said) setMessage(said);
    } finally {
      running.current = false;
    }
  }, undefined);
  const [, share, sharing] = useActionState(async () => {
    const who = `user:${account.trim().replace(/^user:/, "")}`;
    try {
      await update("share", { account: who }, {
        done: "Access granted. Send them the link.",
        unsure: "No reply, so access may have been given. Pressing Give access again is safe.",
        landed: now => now.shares?.[who] === version?.number,
      });
    } finally {
      running.current = false;
    }
  }, undefined);

  // A follow-up whose reply was lost shows up among the jobs.
  useEffect(() => {
    const said = settleStarted(form, state.jobs);
    if (said) setMessage(said);
  }, [form, followUpForm.attempts, state.jobs]);

  function beginSubmit(event: FormEvent<HTMLFormElement>) {
    if (running.current || form.get().sending) {
      event.preventDefault();
      return;
    }
    running.current = true;
  }

  function action(kind: string, extra: object, change: Change, done: () => void) {
    if (running.current) return;
    running.current = true;
    run(async () => {
      try {
        if (await update(kind, extra, change)) done();
      } finally {
        running.current = false;
      }
    });
  }

  const post = (body: object) => mutate<{ job?: Job }>(`artifacts/${encodeURIComponent(artifactId)}`, { expected: artifact?.approved || 0, ...body }, inTime());

  async function read() {
    const [now] = await Promise.all([hearthApi.get<Snapshot>("", inTime()), reload()]);
    return now;
  }

  async function update(kind: string, extra: object, { done, unsure, landed }: Change) {
    if (!artifact || !version) return false;
    try {
      await post({ action: kind, version: version.number, ...extra });
    } catch (error) {
      const now = (await read().catch(() => undefined))?.artifacts?.find(x => x.id === artifactId);
      if (!now || !landed(now)) {
        setMessage(replyLost(error) ? unsure : (error as Error).message);
        return false;
      }
    }
    setMessage(done);
    return true;
  }

  return {
    text, target, account, setAccount, updating, beginSubmit, followUp, followingUp: followingUp || sending, share, sharing,
    setText: (value: string) => form.set(now => ({ ...now, text: value })),
    setTarget: (value: string) => form.set(now => ({ ...now, target: value })),
    problem: version && (attemptFor(followUpForm, version.number)?.said || (refused?.version === version.number && refused.text === text && refused.target === target ? refused.said : undefined)),
    keep: (done: () => void) => action("approve", {}, {
      done: `Version ${version?.number} kept.`,
      unsure: `No reply, so version ${version?.number} may have been kept. Keeping it again is safe.`,
      landed: now => now.approved === version?.number,
    }, done),
    revoke: (who: string, done: () => void) => action("revoke", { account: who }, {
      done: "Sharing stopped.",
      unsure: "No reply, so sharing may not have stopped. Pressing Stop sharing again is safe.",
      landed: now => !now.shares?.[who],
    }, done),
  };
}
