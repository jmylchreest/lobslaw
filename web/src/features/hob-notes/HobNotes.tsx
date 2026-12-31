import { useEffect, useRef } from "react";
import { moveFocus } from "../../lib/focus";
import { keepNote, noteView, useNoteDraft, useWriting } from "../../lib/hobChanges";
import { Button } from "../../ui/button";
import { Card } from "../../ui/card";
import { Field } from "../../ui/field";
import "./hob-notes.css";

/** Standing notes a hob reads with every job. */
export function HobNotes({ name, draftKey, saved, onSave }: { name: string; draftKey: string; saved: string; onSave: () => void }) {
  const draft = useNoteDraft(draftKey), saving = useWriting(draftKey);
  const { text, newer } = noteView(draft, saved);
  const box = useRef<HTMLTextAreaElement>(null);
  // Once saved, a draft is finished with.
  const landed = draft?.text === saved;
  useEffect(() => { if (landed) keepNote(draftKey, undefined); }, [landed, draftKey]);
  const choose = (mine: boolean) => {
    const pressed = document.activeElement;
    keepNote(draftKey, mine ? { text, from: saved } : undefined);
    moveFocus(pressed, box.current);
  };
  return <div className="hb-hob-notes">
    <Card title={`What ${name} should always know`} icon={<Button tone="primary" busy={saving} onClick={onSave}>Save notes</Button>}>
      {newer !== undefined && <div className="hb-hob-notes-newer" role="group" aria-label="The saved note changed">
        <p role="alert">The saved note changed while you were writing. It now reads:</p>
        <blockquote>{newer || "Nothing. It was cleared."}</blockquote>
        <div><Button onClick={() => choose(true)}>Keep mine</Button><Button onClick={() => choose(false)}>Use the newer one</Button></div>
      </div>}
      <Field label="Standing notes">{props => <textarea {...props} ref={box} rows={4} maxLength={4000} value={text}
        onChange={e => keepNote(draftKey, { from: saved, ...draft, text: e.target.value })} />}</Field>
      {draft && draft.text !== saved && <p className="hb-hob-notes-unsaved">Not saved yet.</p>}
    </Card>
  </div>;
}
