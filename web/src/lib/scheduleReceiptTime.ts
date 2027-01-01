import { clock } from "./presentation";

const days = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

export function receiptCadence(schedule = "") {
  const fields = schedule.trim().split(/\s+/);
  const timezone = /^(?:CRON_)?TZ=(.+)$/.exec(fields[0])?.[1];
  if (timezone) fields.shift();
  const expression = fields.join(" ");
  const [minute, hour, day, month, weekday] = fields;
  if (fields.length === 5 && day === "*" && month === "*") {
    if (hour === "*" && weekday === "*") {
      if (minute === "*") return { label: "Every minute", timezone };
      const span = /^\*\/(\d+)$/.exec(minute)?.[1];
      if (span && 60 % Number(span) === 0) return { label: Number(span) === 1 ? "Every minute" : `Every ${span} minutes`, timezone };
      if (minute === "0") return { label: "Hourly", timezone };
    }
    if (minute === "0" && weekday === "*") {
      const span = /^\*\/(\d+)$/.exec(hour)?.[1];
      if (span && 24 % Number(span) === 0) return { label: Number(span) === 1 ? "Hourly" : `Every ${span} hours`, timezone };
    }
    if (/^\d{1,2}$/.test(minute) && /^\d{1,2}$/.test(hour)) {
      const at = `${hour.padStart(2, "0")}:${minute.padStart(2, "0")}`;
      if (weekday === "*") return { label: `Daily at ${at}`, timezone };
      if (/^(?:1-5|mon-fri)$/i.test(weekday)) return { label: `Weekdays at ${at}`, timezone };
      const weekly = /^[0-6]$/.test(weekday) ? days[Number(weekday)] : days.find(d => d.slice(0, 3).toLowerCase() === weekday.toLowerCase());
      if (weekly) return { label: `${weekly}s at ${at}`, timezone };
    }
  }
  return { label: expression || "Custom schedule", timezone };
}

export function receiptZone(timezone: string) {
  try { return new Intl.DateTimeFormat(undefined, { timeZone: timezone }).resolvedOptions().timeZone; }
  catch { return "UTC"; }
}

export function receiptTime(value: string, timezone: string, now = new Date()) {
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return "—";
  const localDate = new Intl.DateTimeFormat(undefined, { timeZone: timezone, dateStyle: "medium" });
  const time = clock(date.valueOf(), timezone);
  return localDate.format(now) === localDate.format(date) ? time : `${localDate.format(date)} · ${time}`;
}

/** Describe embedded schedules using the same words as schedule receipts. */
export function describeEmbeddedSchedules(text: string) {
  return text.replace(/(?<![\w*\/])(?:(?:CRON_)?TZ=[\w/+-]+[ \t]+)?(?:[\d*,/\-]+[ \t]+){4}(?:[\d*,/\-]+|(?:mon|tue|wed|thu|fri|sat|sun)(?:-(?:mon|tue|wed|thu|fri|sat|sun))?)(?![\w*\/])/gi, schedule => {
    const { label, timezone } = receiptCadence(schedule);
    const expression = schedule.replace(/^(?:CRON_)?TZ=\S+\s+/, "").trim().replace(/\s+/g, " ");
    return `${label === expression ? "Custom schedule" : label}${timezone ? ` (${timezone})` : ""}`;
  });
}

/** A cron schedule in words, with its time zone when it names one. */
export function cadenceText(schedule = "") {
  const { label, timezone } = receiptCadence(schedule);
  return timezone ? `${label} · ${timezone}` : label;
}
