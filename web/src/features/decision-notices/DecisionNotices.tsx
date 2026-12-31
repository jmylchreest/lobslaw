import { useLocation } from "react-router-dom";
import { forget, useDecisions } from "../../lib/decisions";
import { revealProse } from "../../lib/hiddenText";
import { requestTitle } from "../../lib/requestList";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Notice } from "../../ui/notice";
import "./decision-notices.css";

/** Says, wherever the reader is, that an answer wasn't taken. */
export function DecisionNotices() {
  const { pathname } = useLocation();
  const failed = [...useDecisions()].filter(([id, decision]) =>
    (decision.phase === "refused" || decision.phase === "lost") && pathname !== `/approvals/${encodeURIComponent(id)}`);
  return <div className="hb-decision-notices">
    {failed.map(([id, decision]) => <Notice key={id}
      title={decision.phase === "refused" ? "An answer wasn’t taken." : "An answer wasn’t confirmed."}
      action={<><ButtonLink to={`/approvals/${encodeURIComponent(id)}`}>Open request</ButtonLink><Button onClick={() => forget(id)}>Dismiss</Button></>}>
      Request: “{revealProse(requestTitle(decision.asked))}”. {decision.message}
    </Notice>)}
  </div>;
}
