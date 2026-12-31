const LIMIT = 15_000;

/** Gives up on a request that gets no answer. */
export const inTime = () => AbortSignal.timeout(LIMIT);

/** Why a request failed, without the browser's own words. */
export function whyNot(error: unknown) {
  const { name, message } = error as Error;
  if (name === "TimeoutError") return "It gave no answer in time.";
  return error instanceof TypeError ? "There is no connection to it." : message;
}
