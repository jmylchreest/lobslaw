import { personName } from "../../lib/personName";
import { useEffect, useId, useRef, type ComponentProps } from "react";
import { SubmitButton } from "../../components/ui";
import { moveFocus } from "../../lib/focus";
import { Button } from "../../ui/button";
import "./share-panel.css";

export interface SharePanelProps {
  id: string;
  version: number;
  /** Only a kept version can be shared. */
  kept: boolean;
  demo: boolean;
  shares: Record<string, number>;
  personOf?: typeof personName;
  link: string;
  account: string;
  onAccount: (value: string) => void;
  action: () => void;
  onSubmit: ComponentProps<"form">["onSubmit"];
  busy: boolean;
  disabled: boolean;
  onStop: (account: string, done: () => void) => void;
  onAnnounce: (message: string) => void;
  onClose: () => void;
}

export function SharePanel({ id, version, kept, demo, shares, personOf = personName, link, account, onAccount, action, onSubmit, busy, disabled, onStop, onAnnounce, onClose }: SharePanelProps) {
  const heading = useRef<HTMLHeadingElement>(null);
  const linkBox = useRef<HTMLInputElement>(null);
  const ids = useId();
  useEffect(() => heading.current?.focus(), []);
  const people = Object.entries(shares);

  function stop(who: string) {
    const from = document.activeElement;
    onStop(who, () => moveFocus(from, heading.current));
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(link);
      onAnnounce("Link copied.");
    } catch {
      // Plain http pages have no clipboard, so select it instead.
      linkBox.current?.select();
      onAnnounce("Copy the selected link.");
    }
  }

  return <section className="hb-share-panel" id={id} aria-labelledby={`${ids}title`} onKeyDown={e => { if (e.key === "Escape") onClose(); }}>
    <div className="hb-share-head">
      <h2 id={`${ids}title`} ref={heading} tabIndex={-1}>Share version {version}</h2>
      <Button icon="close" iconOnly onClick={onClose}>Close sharing</Button>
    </div>
    {kept ? <>
      <p>People see only this version. They can’t change it or see your chat.</p>
      <form action={action} onSubmit={onSubmit}>
        <label htmlFor={`${ids}account`}>Their Hob account{demo ? " (try reviewer)" : ""}</label>
        <input id={`${ids}account`} required value={account} onChange={e => onAccount(e.target.value)} />
        <SubmitButton className="hb-btn primary" busy={busy} disabled={disabled} pendingLabel="Give access">Give access</SubmitButton>
      </form>
    </> : <p>Keep this version to share it.</p>}
    {!!people.length && <>
      <ul className="hb-share-people" aria-label="People with access">
        {people.map(([who, shared], i) => <li key={who}>
          <span><strong id={`${ids}who${i}`}>{personOf(who)}</strong> <small>Version {shared}</small></span>
          <Button describedBy={`${ids}who${i}`} onClick={() => stop(who)}>Stop sharing</Button>
        </li>)}
      </ul>
      <div className="hb-share-link">
        <label htmlFor={`${ids}link`}>Link for people with access</label>
        <input id={`${ids}link`} ref={linkBox} readOnly value={link} onFocus={e => e.target.select()} />
        <Button icon="copy" iconOnly onClick={() => void copy()}>Copy link</Button>
      </div>
    </>}
  </section>;
}
