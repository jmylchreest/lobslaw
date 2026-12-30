import { useEffect, useRef, useTransition } from "react";
import { useDesk } from "../../frame/DeskProvider";
import type { Delivery } from "../../hearth/model";
import { deliveryUpdate } from "../../hearth/presentation";
import type { MenuItem } from "../../ui/menu";

/** Marks a report or note read when seen, and offers its actions while its entry lasts. */
export function useReportDeliveries(artifact: string | undefined, version: number | undefined, note?: string) {
  const { state, mutate, setMessage } = useDesk();
  const [updating, startUpdate] = useTransition();
  const atOpening = useRef<Set<string>>(undefined);
  /** Read, or marked by hand, for this visit. Only a write that worked counts. */
  const settled = useRef(new Set<string>());
  const sending = useRef(new Set<string>());
  const shown = artifact ?? note;
  const deliveries = shown ? (state.deliveries || []).filter(d => (artifact ? d.artifact === artifact : d.id === note)) : [];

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

  // Everything there on opening, then each new version once it is on screen. A refused write is tried again on the next change.
  useEffect(() => {
    if (!shown) return;
    atOpening.current ??= new Set(deliveries.map(d => d.id));
    const due = deliveries.filter(d => (atOpening.current!.has(d.id) || d.version === version) && !settled.current.has(d.id) && !sending.current.has(d.id));
    const unread = due.filter(d => !d.read);
    for (const d of due) (d.read ? settled : sending).current.add(d.id);
    void update(unread, { read: true }).then(done => {
      for (const d of unread) {
        sending.current.delete(d.id);
        if (done) settled.current.add(d.id);
      }
    });
  }, [shown, version, deliveries.map(d => d.id).join()]);

  const read = deliveries.every(d => d.read);
  const archived = deliveries.every(d => d.archived);
  function set(key: "read" | "archived", value: boolean, said: string) {
    startUpdate(async () => {
      const done = await update(deliveries.filter(d => d[key] !== value), { [key]: value }, said);
      if (done && key === "read") for (const d of deliveries) settled.current.add(d.id);
    });
  }
  const items: MenuItem[] = !deliveries.length ? [] : [
    { label: read ? "Mark unread" : "Mark read", icon: "mail", disabled: updating, onSelect: () => set("read", !read, read ? "Marked unread." : "Marked read.") },
    { label: archived ? "Restore" : "Archive", icon: archived ? "restore" : "archive", disabled: updating,
      onSelect: () => set("archived", !archived, archived ? "Restored to Files." : "Archived. It is under Archived in Files.") },
  ];
  return { items, cleared: !!artifact && !deliveries.length };
}
