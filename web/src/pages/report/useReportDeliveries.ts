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
  const deliveries = artifact ? (state.deliveries || []).filter(d => d.artifact === artifact) : [];

  async function update(targets: Delivery[], value: { read?: boolean; archived?: boolean }, said?: string) {
    const request = deliveryUpdate(targets, value);
    if (!request) return;
    try {
      await mutate(`deliveries/${request.id}`, request.body);
      if (said) setMessage(said);
    } catch (e) {
      setMessage((e as Error).message);
    }
  }

  // Everything on opening, then each new version once it is on screen. Never twice, so Mark unread is left alone.
  useEffect(() => {
    if (!artifact) return;
    const fresh = deliveries.filter(d => !seen.current.has(d.id) && (!opened.current || d.version === version));
    opened.current = true;
    for (const d of fresh) seen.current.add(d.id);
    void update(fresh.filter(d => !d.read), { read: true });
  }, [artifact, version, deliveries.map(d => d.id).join()]);

  const read = deliveries.every(d => d.read);
  const archived = deliveries.every(d => d.archived);
  const set = (key: "read" | "archived", value: boolean, said: string) =>
    startUpdate(() => update(deliveries.filter(d => d[key] !== value), { [key]: value }, said));
  const items: MenuItem[] = !deliveries.length ? [] : [
    { label: read ? "Mark unread" : "Mark read", icon: "mail", disabled: updating, onSelect: () => set("read", !read, read ? "Marked unread." : "Marked read.") },
    { label: archived ? "Restore" : "Archive", icon: archived ? "restore" : "archive", disabled: updating,
      onSelect: () => set("archived", !archived, archived ? "Restored to Files." : "Archived. It is under Archived in Files.") },
  ];
  return { items, cleared: !!artifact && !deliveries.length };
}
