import { Link } from "react-router-dom";
import "./link-list.css";

export function LinkList({ items }: { items: readonly { key: string; label: string; to: string }[] }) {
  return <ul className="hb-link-list">{items.map(item => <li key={item.key}><Link to={item.to}>{item.label}</Link></li>)}</ul>;
}
