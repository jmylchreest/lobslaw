import type { MouseEvent, Ref } from "react";
import { Link } from "react-router-dom";
import { HobPortrait } from "../../hearth/HobPortrait";
import { Button } from "../../ui/button";
import "./chat-panel.css";

type Props = { hob: { id: string; name: string } } & (
  { ref?: Ref<HTMLButtonElement>; onOpen: () => void; title: string; to?: never } |
  { to: string; state: unknown; onFollow: (event: MouseEvent) => void });

/** Opens the panel, or the full chat where it won't fit. */
export function ChatButton(props: Props) {
  const content = <><HobPortrait bot={props.hob.id} size={40} /><span>Chat</span></>;
  const name = `Chat with ${props.hob.name}`;
  if (props.to !== undefined) return <Link className="hb-chat-open" to={props.to} state={props.state} aria-label={name} onClick={props.onFollow}>{content}</Link>;
  return <button ref={props.ref} type="button" className="hb-chat-open" aria-label={name} aria-keyshortcuts="Meta+J Control+J" title={props.title} onClick={props.onOpen}>{content}</button>;
}

/** On the full chat page, for someone who widened it. */
export function PutBackButton({ onClick }: { onClick: () => void }) {
  return <Button tone="hb-head-btn" icon="sidebar" onClick={onClick}>Put chat back beside the page</Button>;
}
