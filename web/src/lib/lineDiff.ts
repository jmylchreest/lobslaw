/** Line numbers removed from one text and added to another. */
export interface LineDiff { removed: Set<number>; added: Set<number> }

/** Longest common lines (Myers). Null when too much differs. */
export function diffLines(before: readonly string[], after: readonly string[], limit = 2000): LineDiff | null {
  let start = 0, endA = before.length, endB = after.length;
  while (start < endA && start < endB && before[start] === after[start]) start++;
  while (endA > start && endB > start && before[endA - 1] === after[endB - 1]) { endA--; endB--; }
  const a = before.slice(start, endA), b = after.slice(start, endB);
  const removed = new Set<number>(), added = new Set<number>();
  // One side empty needs no search.
  if (!a.length || !b.length) {
    a.forEach((_, i) => removed.add(start + i));
    b.forEach((_, i) => added.add(start + i));
    return { removed, added };
  }
  const max = Math.min(a.length + b.length, limit), mid = max + 1;
  const far = new Int32Array(2 * max + 3);
  const trace: Int32Array[] = [];
  const down = (row: Int32Array, at: number, k: number, d: number) => k === -d || (k !== d && row[at + k - 1] < row[at + k + 1]);
  for (let d = 0; d <= max; d++) {
    let done = false;
    for (let k = -d; k <= d && !done; k += 2) {
      let x = down(far, mid, k, d) ? far[mid + k + 1] : far[mid + k - 1] + 1;
      while (x < a.length && x - k < b.length && a[x] === b[x - k]) x++;
      far[mid + k] = x;
      done = x >= a.length && x - k >= b.length;
    }
    if (done) {
      for (let x = a.length, y = b.length, back = d; back > 0; back--) {
        const row = trace[back - 1], at = back - 1, k = x - y;
        const inserted = down(row, at, k, back);
        const from = inserted ? k + 1 : k - 1;
        x = row[at + from];
        y = x - from;
        if (inserted) added.add(start + y); else removed.add(start + x);
      }
      return { removed, added };
    }
    trace.push(far.slice(mid - d, mid + d + 1));
  }
  return null;
}
