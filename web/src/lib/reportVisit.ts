/** Only the reader changes which version a visit shows. */
export interface ReportVisit {
  shown: number;
  /** The version the address asks for. */
  asked: string | null;
  /** The newest when the page opened, for an address naming none. */
  opened: number;
  /** The newest there on opening, or shown since. */
  known: number;
}

/** The visit now. The same object when nothing changed. */
export function reportVisit(was: ReportVisit | undefined, asked: string | null, versions: number[]): ReportVisit {
  const newest = versions[versions.length - 1], opened = was?.opened ?? newest;
  const shown = was && was.asked === asked ? was.shown : versions.find(number => number === Number(asked)) ?? opened;
  const known = Math.max(was?.known ?? newest, shown);
  return was && was.shown === shown && was.asked === asked && was.known === known ? was : { shown, asked, opened, known };
}

/** Only if the reader hasn't seen it. */
export const arrivedSince = (visit: ReportVisit, versions: number[]) => versions[versions.length - 1] > visit.known ? versions[versions.length - 1] : undefined;
