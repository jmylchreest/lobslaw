import { GatePage } from "../templates/gate-page";
import { Button } from "../ui/button";

export function Opening() {
  return <main id="hearth-main" className="hb-opening" tabIndex={-1}>
    <div role="status">
      <p className="hb-opening-title">Opening the workshop</p>
      <p>Fetching your hobs and their work.</p>
    </div>
  </main>;
}

export function Unreachable({ detail, onRetry }: { detail?: string; onRetry: () => void }) {
  const offline = navigator.onLine === false;
  return <GatePage title={offline ? "You’re offline" : "We can’t reach Hob"}>
    <p role="status">{offline ? "Reconnect and we’ll carry on." : "It may be restarting. Your work is safe on the server."}</p>
    {detail && <p><small>{detail}</small></p>}
    <Button tone="primary wide" onClick={onRetry}>Try now</Button>
  </GatePage>;
}
