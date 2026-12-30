import { Link } from "react-router-dom";
import { use } from "react";
import { HobPortrait, PortraitSlots } from "../../hearth/HobPortrait";
import { fileTime, type FileItem } from "../../hearth/presentation";
import "./file-card.css";

// In the order of the drawn hobs: Bracken, Fern, Pip.
const TINTS = ["green", "peach", "blue"];

/** A card on wide screens, a row on phones. */
export function FileCard({ file, hob, onOpen }: { file: FileItem; hob: string; onOpen: () => void }) {
  const tint = TINTS[(use(PortraitSlots).get(file.bot) ?? 0) % TINTS.length];
  const unread = file.unread.length > 0;
  return <Link className="hb-file-card" data-tint={tint} to={file.to} onClick={onOpen}
    // A middle click opens a new tab.
    onAuxClick={event => { if (event.button === 1) onOpen(); }}>
    <span className="hb-file-card-body">
      <strong>{file.title}</strong>
      <span className="hb-file-card-meta">
        <span className="hb-file-card-kind">{file.format}, </span>
        {file.version && `version ${file.version}, `}<time dateTime={file.date}>{fileTime(file.date)}</time>
      </span>
      {file.approved && <span className="hb-file-card-approved">Approved</span>}
      <span className="sr-only">, from {hob}</span>
    </span>
    <span className="hb-file-card-band">
      <HobPortrait bot={file.bot} size={40} />
      <span className="hb-file-card-format">{file.format}</span>
    </span>
    {unread && <span className="hb-file-card-dot"><span className="sr-only">, unread</span></span>}
  </Link>;
}
