import { fileHref, type FileInfo } from "../../lib/model";
import { fileKilobytes } from "../../lib/presentation";
import { ButtonLink } from "../../ui/button-link";
import { Menu } from "../../ui/menu";
import "./download-button.css";

/** One file downloads at once; several are listed first. */
export function DownloadButton({ artifact, version, files = [], shared = false, report = false, tone }: { artifact: string; version: number; files?: FileInfo[]; shared?: boolean; report?: boolean; tone?: string }) {
  if (!files.length) return null;
  if (files.length > 1) return <span className="hb-download"><Menu tone={tone} label="Download" icon="download"
    items={files.map(f => ({ label: f.name, detail: `${fileKilobytes(f.size)} KB`, href: fileHref(artifact, version, f.format, shared), download: f.name }))} /></span>;
  const [file] = files;
  return <span className="hb-download"><ButtonLink tone={tone} icon="download" href={fileHref(artifact, version, file.format, shared)} download={file.name}>{report ? `Download report (.${file.format})` : `Download .${file.format}`}</ButtonLink></span>;
}
