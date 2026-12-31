/** Used when neither a saved zone nor the browser's is a usable IANA zone. */
export const FALLBACK_TIMEZONE = "UTC";

// An IANA name ("Europe/London", "UTC"), not an offset like "+01:00" that some engines also accept; the server loads zones by name.
const ianaName = /^(?:UTC|[A-Za-z_]+(?:\/[A-Za-z0-9_+-]+)+)$/;

export function isTimeZone(zone: string | undefined): zone is string {
  if (!zone || !ianaName.test(zone)) return false;
  try {
    new Intl.DateTimeFormat("en", { timeZone: zone });
    return true;
  } catch {
    return false;
  }
}

/** The browser's own zone, or UTC when the browser can't name a valid one. */
export function browserTimeZone() {
  try {
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    return isTimeZone(zone) ? zone : FALLBACK_TIMEZONE;
  } catch {
    return FALLBACK_TIMEZONE;
  }
}

/** A saved zone when there is one, otherwise the browser's. */
export const timeZoneOrBrowser = (zone: string | undefined) => zone || browserTimeZone();
