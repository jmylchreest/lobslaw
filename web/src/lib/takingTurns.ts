/** Never runs a job twice at once. A pressing call waits its turn; others are skipped. */
export function takingTurns(job: (pressing: boolean) => Promise<void>) {
  let last: Promise<void> | undefined;
  return function run(pressing = false) {
    if (last && !pressing) return last;
    const next: Promise<void> = Promise.resolve(last).then(() => job(pressing)).finally(() => { if (last === next) last = undefined; });
    last = next;
    return next;
  };
}
