export interface Line { entry?: string; text: string | null }

/** A scrolled-to line: which message, how far in, and from the top. */
export interface Place extends Line { inEntry: number; inAll: number; offset: number }

export function placeAt(lines: readonly Line[], at: number, offset: number): Place {
  const { entry, text } = lines[at];
  return { entry, text, offset, inAll: at, inEntry: lines.slice(0, at).filter(line => line.entry === entry).length };
}

/** Nearest line with the same words, else the same position. */
function near<T extends Line>(lines: readonly T[], at: number, text: string | null): T | undefined {
  const same = lines.flatMap((line, i) => line.text === text ? [i] : []);
  return lines[same.sort((a, b) => Math.abs(a - at) - Math.abs(b - at))[0] ?? at];
}

/** Jobs above it may not have loaded yet. */
export function placedLine<T extends Line>(lines: readonly T[], place: Place): T | undefined {
  const own = lines.filter(line => line.entry === place.entry);
  return own.length ? near(own, place.inEntry, place.text) ?? own.at(-1) : near(lines, place.inAll, place.text);
}
