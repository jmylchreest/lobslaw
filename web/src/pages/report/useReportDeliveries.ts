import { useEffect, useRef, useTransition } from "react";
import { useDesk } from "../../frame/DeskProvider";
import type { Delivery } from "../../hearth/model";
import { deliveryUpdate } from "../../hearth/presentation";
import type { MenuItem } from "../../ui/menu";

/** Marks a report read when seen, and offers the Inbox's actions while its entry lasts. */
export function useReportDeliveries(artifact: string | undefined, version: number | undefined) {
  const { state, mutate, setMessage } = useDesk();
  const [updating, startUpdate] = useTransition();
  const opened = useRef(false);
  const seen = useRef(new Set<string>());
  const byHand = useRef(new Set<string>());
  const deliveries = artifact ? (state.deliveries || []).filter(d => d.artifact === artifact) : [];

  async function update(targets: Delivery[], value: { read?: boolean; archived?: boolean }, said?: string) {
    const request = deliveryUpdate(targets, value);
    if (!request) return true;
    try {
      await mutate(`deliveries/${request.id}`, request.body);
      if (said) setMessage(said);
      return true;
    } catch (e) {
      setMessage((e as Error).message);
      return false;
    }
  }

  // Everything on opening, then each new version once it is on screen. Anything marked by hand is left alone.
  useEffect(() => {
    if (!artifact) return;
    const fresh = deliveries.filter(d => !seen.current.has(d.id) && !byHand.current.has(d.id) && (!opened.current || d.version === version));
    opened.current = true;
    for (const d of fresh) seen.current.add(d.id);
    // A refused write is tried again the next time that version is shown.
    void update(fresh.filter(d => !d.read), { read: true }).then(done => { if (!done) for (const d of fresh) seen.current.delete(d.id); });
  }, [artifact, version, deliveries.map(d => d.id).join()]);

  const read = deliveries.every(d => d.read);
  const archived = deliveries.every(d => d.archived);
  function set(key: "read" | "archived", value: boolean, said: string) {
    if (key === "read") for (const d of deliveries) byHand.current.add(d.id);
    startUpdate(async () => void await update(deliveries.filter(d => d[key] !== value), { [key]: value }, said));
  }
  const items: MenuItem[] = !deliveries.length ? [] : [
    { label: read ? "Mark unread" : "Mark read", icon: "mail", disabled: updating, onSelect: () => set("read", !read, read ? "Marked unread." : "Marked read.") },
    { label: archived ? "Restore" : "Archive", icon: archived ? "restore" : "archive", disabled: updating,
      onSelect: () => set("archived", !archived, archived ? "Restored to Files." : "Archived. It is under Archived in Files.") },
  ];
  return { items, cleared: !!artifact && !deliveries.length };
}
