import { useEffect, useState } from "react";
import { useParams } from "react-router-dom";
import { DownloadButton } from "../../features/download-button";
import { ReportDocument } from "../../features/report-document";
import { useDesk } from "../../frame/DeskProvider";
import { hearthApi, type SharedArtifact } from "../../hearth/model";
import { ReaderPage } from "../../templates/reader-page";

/** What someone given access may see: one version and its files. */
export function SharedReport() {
  const { state } = useDesk();
  const { artifactId = "" } = useParams();
  const [a, setA] = useState<SharedArtifact>();
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    setA(undefined);
    setError("");
    void hearthApi.get<SharedArtifact>(`shared/${encodeURIComponent(artifactId)}`)
      .then(v => { if (live) setA(v); })
      .catch(() => { if (live) setError("This version is unavailable to your account."); });
    return () => { live = false; };
  }, [artifactId]);
  const v = a?.versions[0];

  return <ReaderPage title={a && v ? a.title : "Shared report"} eyebrow={v && `Shared report · version ${v.number}`}
    status={!v && (error || "Opening shared report…")}
    end={a && v && <DownloadButton artifact={a.id} version={v.number} files={v.files} shared />}>
    {v && <ReportDocument key={v.number} text={v.text} demo={state.demo} />}
  </ReaderPage>;
}
