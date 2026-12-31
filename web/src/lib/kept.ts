/** State that outlives the page which shows it. */
export interface Kept<T> {
  get: () => T;
  set: (change: (now: T) => T) => void;
  subscribe: (listener: () => void) => () => void;
}

export function kept<T>(initial: T): Kept<T> {
  let value = initial;
  const listeners = new Set<() => void>();
  return {
    get: () => value,
    set: change => { value = change(value); listeners.forEach(listener => listener()); },
    subscribe: listener => { listeners.add(listener); return () => { listeners.delete(listener); }; },
  };
}
