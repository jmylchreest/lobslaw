import { useActionState, useRef, useState, type FormEvent } from "react";
import { useAsyncAction } from "../../components/ui";
import { useDesk } from "../../frame/DeskProvider";
import type { Artifact, Version } from "../../hearth/model";

/** Every change to a report, one at a time. */
export function useReportUpdates(artifact: Artifact | undefined, version: Version | undefined) {
  const { mutate, setMessage } = useDesk();
  const [text, setText] = useState("");
  const [account, setAccount] = useState("");
  const [target, setTarget] = useState("");
  const running = useRef(false);
  const { pending: updating, run } = useAsyncAction();
  const [, followUp, followingUp] = useActionState(async () => {
    try {
      await update(target ? "handoff" : "revise", { text, bot: target });
    } finally {
      running.current = false;
    }
  }, undefined);
  const [, share, sharing] = useActionState(async () => {
    try {
      await update("share", { account: `user:${account.trim().replace(/^user:/, "")}` });
    } finally {
      running.current = false;
    }
  }, undefined);

  function beginSubmit(event: FormEvent<HTMLFormElement>) {
    if (running.current) {
      event.preventDefault();
      return;
    }
    running.current = true;
  }

  function action(kind: string, extra: object = {}, done?: () => void) {
    if (running.current) return;
    running.current = true;
    run(async () => {
      try {
        if (await update(kind, extra)) done?.();
      } finally {
        running.current = false;
      }
    });
  }

  async function update(kind: string, extra: object = {}) {
    if (!artifact || !version) return false;
    try {
      await mutate(`artifacts/${encodeURIComponent(artifact.id)}`, {
        action: kind,
        expected: artifact.approved || 0,
        version: version.number,
        ...extra,
      });
      setMessage(
        kind === "revise" ? "Revision queued. It will appear in your Inbox."
          : kind === "handoff" ? "Handoff queued."
          : kind === "share" ? "Access granted. Send them the link."
          : kind === "revoke" ? "Sharing stopped."
          : `Version ${version.number} kept.`,
      );
      // Anything typed since it was sent stays.
      if (kind === "revise" || kind === "handoff") setText(now => now === text ? "" : now);
      return true;
    } catch (error) {
      setMessage((error as Error).message);
      return false;
    }
  }

  return {
    text, setText, account, setAccount, target, setTarget, updating, beginSubmit, followUp, followingUp, share, sharing,
    keep: (done: () => void) => action("approve", {}, done),
    revoke: (who: string, done: () => void) => action("revoke", { account: who }, done),
  };
}
