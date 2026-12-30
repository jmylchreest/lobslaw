/** A line someone had scrolled to, and how far it was from the top. */
export interface Place { line: number; text: string | null; offset: number }

/** Finds that line again. Jobs above it can load later, so its words count before its number. */
export function placedLine<T extends { textContent: string | null }>(lines: readonly T[], { line, text }: Place): T | undefined {
  const same = lines.flatMap((row, i) => row.textContent === text ? [i] : []);
  const nearest = same.sort((a, b) => Math.abs(a - line) - Math.abs(b - line))[0];
  return lines[nearest ?? line];
}
