import { useState, type FormEvent } from "react";
import { Icon } from "../../hearth/Icon";
import "./ask-box.css";

/** A one line message box that hands its words on. */
export function AskBox({ label, placeholder, send, onSend }: { label: string; placeholder: string; send: string; onSend: (text: string) => void }) {
  const [text, setText] = useState("");
  function submit(event: FormEvent) {
    event.preventDefault();
    onSend(text.trim());
    setText("");
  }
  return <form className="hb-ask-box" onSubmit={submit}>
    <input type="text" aria-label={label} placeholder={placeholder} value={text} onChange={event => setText(event.target.value)} enterKeyHint="go" />
    <button type="submit" aria-label={send} title={send}><Icon name="arrow" size={18} /></button>
  </form>;
}
