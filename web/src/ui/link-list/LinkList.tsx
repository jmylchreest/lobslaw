import { Link } from "react-router-dom";
import "./link-list.css";

export function LinkList({ items }: { items: readonly { key: string; label: string; to: string; note?: string }[] }) {
  return <ul className="hb-link-list">{items.map(item => <li key={item.key}><Link to={item.to}>{item.note ? <><span>{item.label}</span><small>{item.note}</small></> : item.label}</Link></li>)}</ul>;
}
