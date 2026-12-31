import { useState } from "react";

/** What outlives a form's page. */
export interface KeptForm<Memory, Sent> {
  /** Held in a ref, so typing redraws nothing else. */
  memory: Memory;
  sending: boolean;
  setSending: (sending: boolean) => void;
  /** Goes up when the draft is cleared, to redraw the page. */
  round: number;
  /** Clears the draft, unless it has changed since it was sent. */
  clear: (sent: Sent) => void;
}

export function useKeptForm<Draft, Memory extends { draft: Draft }, Sent>(first: () => Memory, empty: Draft, unchanged: (draft: Draft, sent: Sent) => boolean): KeptForm<Memory, Sent> {
  const [memory] = useState(first);
  const [sending, setSending] = useState(false);
  const [round, setRound] = useState(0);
  return {
    memory, sending, setSending, round,
    clear: sent => {
      if (!unchanged(memory.draft, sent)) return;
      memory.draft = empty;
      setRound(r => r + 1);
    },
  };
}
