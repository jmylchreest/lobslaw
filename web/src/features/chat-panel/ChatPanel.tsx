import { useImperativeHandle, useLayoutEffect, useRef, type ReactNode, type Ref } from "react";
import { flushSync } from "react-dom";
import { HobPortrait } from "../../hearth/HobPortrait";
import { Button } from "../../ui/button";
import { focusComposer } from "./focus";
import "./chat-panel.css";

export interface PanelHob { id: string; name: string }
export interface ChatPanelHandle { composer: () => void; widen: () => void }

type Props = {
  ref?: Ref<ChatPanelHandle>; hob: PanelHob & { role: string; note?: string }; others: PanelHob[];
  onPick: (id: string) => void; onWiden: () => void; onClose: () => void; children: ReactNode;
};

/** A hob's chat beside the page. */
export function ChatPanel({ ref, hob, others, onPick, onWiden, onClose, children }: Props) {
  const root = useRef<HTMLElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const widen = useRef<HTMLButtonElement>(null);
  const waiting = useRef<() => void>(undefined);
  useImperativeHandle(ref, () => ({
    composer: () => {
      waiting.current?.();
      waiting.current = focusComposer(root.current, heading.current);
    },
    widen: () => widen.current?.focus(),
  }), []);
  // A wait for one hob's box must not land in another's.
  useLayoutEffect(() => () => waiting.current?.(), [hob.id]);
  useLayoutEffect(() => {
    const panel = root.current;
    return () => { if (panel?.contains(document.activeElement)) document.getElementById("hearth-main")?.focus({ preventScroll: true }); };
  }, []);
  return <aside ref={root} className="hb-chat-panel hb-bubbles" aria-label="Chat">
    <header className="hb-chat-panel-head">
      <HobPortrait bot={hob.id} size={46} />
      <div className="hb-chat-panel-name">
        <h2 ref={heading} tabIndex={-1}>{hob.name}</h2>
        <p>{hob.role}</p>
      </div>
      {!!others.length && <div className="hb-chat-panel-hobs" role="group" aria-label="Switch hob">
        {others.map(other => <button key={other.id} type="button" aria-label={`Chat with ${other.name}`} title={`Chat with ${other.name}`} onClick={() => {
          flushSync(() => onPick(other.id));
          heading.current?.focus();
        }}><HobPortrait bot={other.id} size={32} /></button>)}
      </div>}
      <div className="hb-chat-panel-tools">
        <Button ref={widen} tone="ghost" icon="expand" iconOnly onClick={onWiden}>Widen chat</Button>
        <Button tone="ghost" icon="close" iconOnly onClick={onClose}>Close chat</Button>
      </div>
    </header>
    {hob.note && <p className="hb-chat-panel-note">{hob.note}</p>}
    {children}
  </aside>;
}
