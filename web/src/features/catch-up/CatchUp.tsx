import { Button } from "../../ui/button";
import "./catch-up.css";

/** Checks every source again and says when it last did. */
export function CatchUp({ said, onCheck }: { said: string; onCheck: () => void }) {
  return <div className="hb-catch">
    <span role="status">{said}</span>
    {/* Never disabled, so a press keeps focus. */}
    <Button onClick={onCheck}>Catch me up</Button>
  </div>;
}
