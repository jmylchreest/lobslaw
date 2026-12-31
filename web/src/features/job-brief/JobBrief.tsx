import { useRef } from "react";
import { Link } from "react-router-dom";
import { Markdown } from "../../components/Markdown";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Card } from "../../ui/card";
import { KeepFocus } from "../../ui/keep-focus";
import "./job-brief.css";

export interface JobBriefProps {
  title: string;
  request?: string;
  /** Number, where it came from and when. */
  facts: { words: string; to?: string }[];
  error?: string;
  links: { to: string; label: string }[];
  message: string;
  onMessage: () => void;
  onStop?: () => void;
  onRetry?: () => void;
  /** The job this one was started again as. */
  again?: { to: string; words: string };
  busy?: boolean;
}

/** What was asked, where it came from and what can be done about it. */
export function JobBrief({ title, request, facts, error, links, message, onMessage, onStop, onRetry, again, busy }: JobBriefProps) {
  const actions = useRef<HTMLDivElement>(null);
  // Where the keyboard goes when a pressed button becomes a link.
  const onward = { get current() { return actions.current?.querySelector("a") ?? null; } };
  return <Card title={title} foot={links.map(link => <Link key={link.to} to={link.to}>{link.label}</Link>)}>
    {request
      ? <div className="hb-job-request" tabIndex={0} role="group" aria-label="The request"><Markdown under={2}>{request}</Markdown></div>
      : <p>The request is in the main chat.</p>}
    <p className="hb-job-facts">{facts.map((fact, i) => <span key={i}>{fact.to ? <Link to={fact.to}>{fact.words}</Link> : fact.words}</span>)}</p>
    {error && <p className="hb-job-error" role="alert">{error}</p>}
    <KeepFocus fallback={onward}>
      <div ref={actions} className="hb-job-actions">
        <Button onClick={onMessage}>{message}</Button>
        {onStop && <Button busy={busy} onClick={onStop}>Stop this job</Button>}
        {onRetry && <Button busy={busy} onClick={onRetry}>Start again</Button>}
        {again && <ButtonLink to={again.to}>{again.words}</ButtonLink>}
      </div>
    </KeepFocus>
  </Card>;
}
