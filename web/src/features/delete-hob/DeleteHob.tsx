import { useLayoutEffect, useRef, useState } from "react";
import type { BotDeleteImpact } from "../../api";
import { impactText, latestOnly } from "../../lib/hobChanges";
import { moveFocus } from "../../lib/focus";
import { Button } from "../../ui/button";
import { Card } from "../../ui/card";
import "./delete-hob.css";

/** Delete, only after saying what it cancels. */
export function DeleteHob({ name, leads, loadImpact, onDelete }: { name: string; leads?: string; loadImpact: () => Promise<BotDeleteImpact>; onDelete: () => void }) {
  const [asked, setAsked] = useState<{ impact?: BotDeleteImpact; error?: string }>();
  const reads = useRef(latestOnly());
  const open = useRef<HTMLButtonElement>(null);
  const keep = useRef<HTMLButtonElement>(null);
  const box = useRef<HTMLDivElement>(null);
  const turned = useRef(false);
  const confirming = !!asked;

  // The pressed button goes, so focus moves to its neighbour.
  useLayoutEffect(() => {
    if (turned.current) moveFocus(null, confirming ? keep.current : open.current);
    turned.current = false;
  }, [confirming]);
  // Deleting takes the card away with focus in it.
  useLayoutEffect(() => {
    const held = box.current!;
    return () => { if (held.contains(document.activeElement)) queueMicrotask(() => moveFocus(null, document.getElementById("hearth-main"))); };
  }, []);

  // Delete stays off until the counts land; a dropped read is ignored.
  function ask() {
    turned.current = true;
    setAsked({});
    const read = reads.current.start();
    loadImpact().then(
      impact => { if (read.current()) setAsked({ impact }); },
      error => { if (read.current()) setAsked({ error: error instanceof Error ? error.message : String(error) }); },
    );
  }
  function cancel() {
    reads.current.cancel();
    turned.current = true;
    setAsked(undefined);
  }

  return <div className="hb-delete-hob" ref={box}>
    <Card title={`Delete ${name}`}>
      {leads ? <p>{name} leads {leads}; give that team another lead before deleting {name}.</p>
        : asked ? <div role="group" aria-label={`Delete ${name}`}>
          {asked.impact ? impactText(name, asked.impact).map(line => <p key={line}>{line}</p>)
            : asked.error ? <p role="alert">{asked.error}</p>
            : <p>Checking what this cancels…</p>}
          <div className="hb-delete-hob-actions">
            <Button tone="danger" disabled={!asked.impact} onClick={onDelete}>Delete hob</Button>
            <Button ref={keep} onClick={cancel}>Keep</Button>
          </div>
        </div>
        : <div><Button ref={open} onClick={ask}>Delete hob…</Button></div>}
    </Card>
  </div>;
}
