import { use } from "react";
import { useParams } from "react-router-dom";
import { ReportDocument, WorkRecord } from "../../features/report-document";
import { Beside } from "../../frame/beside";
import { useDesk } from "../../frame/DeskProvider";
import { botName, deliveryKind } from "../../hearth/presentation";
import { ReaderPage } from "../../templates/reader-page";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { useReportDeliveries } from "./useReportDeliveries";
import { written } from "./written";

const allFiles = <ButtonLink to="/artifacts" icon="back">All files</ButtonLink>;

/** A delivery with no saved file: a note, a reminder or an update. */
export function DeliveryNote() {
  const { deliveryId = "" } = useParams();
  return <DeliveryNoteView key={deliveryId} id={deliveryId} />;
}

export function DeliveryNoteView({ id }: { id: string }) {
  const { state, bots } = useDesk();
  const beside = use(Beside);
  const delivery = state.deliveries?.find(d => d.id === id);
  const actions = useReportDeliveries(undefined, undefined, delivery?.id);

  if (!delivery) return <ReaderPage title="Delivery not found" start={allFiles} status="That delivery isn’t here.">
    <ButtonLink to="/artifacts?show=archived">Look in Archived</ButtonLink>
  </ReaderPage>;

  const name = botName(bots, delivery.bot);
  const job = state.jobs?.find(j => j.id === delivery.job);
  const { label } = deliveryKind(delivery);

  return <ReaderPage title={delivery.title} eyebrow={`${name}, ${written(delivery.date)}${label === "Delivery" ? "" : ` · ${label}`}`} start={allFiles}
    end={<>{actions.items.map(item => <Button key={item.icon === "mail" ? "read" : "archive"} icon={item.icon} onClick={() => item.onSelect?.()}>{item.label}</Button>)}</>}
    bar={!beside && bots.some(b => b.id === delivery.bot) && <ButtonLink to={`/bots/${encodeURIComponent(delivery.bot)}`} icon="chat">Ask {name}</ButtonLink>}>
    <ReportDocument text={delivery.text} demo={state.demo} />
    {job && <WorkRecord job={job} />}
  </ReaderPage>;
}
