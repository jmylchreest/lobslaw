import { useState } from "react";
import { Button } from "../../ui/button";
import { Card } from "../../ui/card";
import { Field } from "../../ui/field";
import "./hob-notes.css";

/** Standing notes a hob reads with every job. */
export function HobNotes({ name, saved, onSave }: { name: string; saved: string; onSave: (text: string) => Promise<unknown> }) {
  const [{ text, from }, setDraft] = useState({ text: saved, from: saved });
  const [saving, setSaving] = useState(false);
  // A newer saved note replaces the box only if it was untouched.
  if (saved !== from) setDraft({ text: text === from ? saved : text, from: saved });
  const save = () => { setSaving(true); void onSave(text).finally(() => setSaving(false)); };
  return <div className="hb-hob-notes">
    <Card title={`What ${name} should always know`} icon={<Button tone="primary" busy={saving} onClick={save}>Save notes</Button>}>
      <Field label="Standing notes">{props => <textarea {...props} rows={4} maxLength={4000} value={text} onChange={e => setDraft({ text: e.target.value, from })} />}</Field>
    </Card>
  </div>;
}
