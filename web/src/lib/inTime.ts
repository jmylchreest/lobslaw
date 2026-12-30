const LIMIT = 15_000;

/** Gives up on a request that gets no answer. */
export const inTime = () => AbortSignal.timeout(LIMIT);
