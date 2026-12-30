import { fileHref, type FileInfo } from "../../hearth/model";
import { fileKilobytes } from "../../hearth/presentation";
import { ButtonLink } from "../../ui/button-link";
import { Menu } from "../../ui/menu";

/** One file downloads at once; several are listed first. */
export function DownloadButton({ artifact, version, files = [], shared = false }: { artifact: string; version: number; files?: FileInfo[]; shared?: boolean }) {
  if (!files.length) return null;
  if (files.length > 1) return <Menu label="Download" icon="download"
    items={files.map(f => ({ label: f.name, detail: `${fileKilobytes(f.size)} KB`, href: fileHref(artifact, version, f.format, shared), download: f.name }))} />;
  const [file] = files;
  return <ButtonLink icon="download" label={`Download ${file.name}`} href={fileHref(artifact, version, file.format, shared)} download={file.name}>Download</ButtonLink>;
}
