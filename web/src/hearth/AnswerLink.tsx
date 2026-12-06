import { Link } from "react-router-dom";
import { Icon } from "./Icon";

export function AnswerLink({ to, name }: { to: string; name: string }) {
  return <Link className="hb-btn primary hb-answer" to={to}>Answer {name} <Icon name="arrow" size={15}/></Link>;
}
