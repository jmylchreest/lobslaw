// Times in lists: a 24-hour clock in the workspace's zone.
const DAY = 24 * 60 * 60 * 1000;

/** The day in a named zone, as YYYY-MM-DD. */
export const dayIn = (at: number, zone: string) => new Intl.DateTimeFormat("en-CA", { timeZone: zone, year: "numeric", month: "2-digit", day: "2-digit" }).format(at);

const clockIn = (at: number, zone: string) => new Intl.DateTimeFormat("en-GB", { timeZone: zone, hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(at);

function dateIn(at: number, now: number, zone: string) {
  const year = dayIn(at, zone).slice(0, 4) !== dayIn(now, zone).slice(0, 4);
  return new Intl.DateTimeFormat("en-GB", { timeZone: zone, day: "numeric", month: "short", ...(year && { year: "numeric" }) }).format(at);
}

/** When something ended: the clock today, else the date. */
export const endedWhen = (at: number, now: number, zone: string) => dayIn(at, zone) === dayIn(now, zone) ? clockIn(at, zone) : dateIn(at, now, zone);

/** When something runs: a weekday only within the next six days. */
export function runWhen(at: number, now: number, zone: string) {
  const days = (Date.parse(dayIn(at, zone)) - Date.parse(dayIn(now, zone))) / DAY;
  if (days === 0) return clockIn(at, zone);
  const day = days > 0 && days < 7 ? new Intl.DateTimeFormat("en-GB", { timeZone: zone, weekday: "short" }).format(at) : dateIn(at, now, zone);
  return `${day} ${clockIn(at, zone)}`;
}
