import { Link } from "react-router-dom";
import { use } from "react";
import { HobPortrait, PortraitSlots } from "../hob-portrait";
import { fileTime, type FileItem } from "../../lib/presentation";
import { Icon } from "../../ui/icon";
import "./file-card.css";

// In the order of the drawn hobs: Bracken, Hazel, Quill.
const TINTS = ["green", "peach", "blue"];

/** A card on wide screens, a row on phones. */
export function FileCard({ file, hob, singleHob = false }: { file: FileItem; hob: string; singleHob?: boolean }) {
  const tint = TINTS[(use(PortraitSlots).get(file.bot) ?? 0) % TINTS.length];
  const unread = file.unread.length > 0;
  return <Link className="hb-file-card" data-tint={tint} to={file.to}>
    <span className="hb-file-card-body">
      <strong>{file.title}</strong>
      <span className="hb-file-card-meta">
        <span className="hb-file-card-kind">{file.format} · </span>
        <time dateTime={file.date}>{fileTime(file.date)}</time>
      </span>
      {file.version && <span className="hb-file-card-version">version {file.version}</span>}
      {file.approved && <span className="hb-file-card-approved">Kept</span>}
      <span className="sr-only">, from {hob}</span>
    </span>
    <span className="hb-file-card-band">
      {singleHob ? <span className="hb-file-card-icon"><Icon name={file.format === "Note" ? "note" : "document"} size={20} /></span> : <HobPortrait bot={file.bot} size={38} />}
      <span className="hb-file-card-format">{file.format}</span>
    </span>
    {unread && <span className="hb-file-card-dot"><span className="sr-only">, unread</span></span>}
  </Link>;
}
