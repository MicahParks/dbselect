import { useCallback, useState } from "react";

/** persisted is what localStorage keeps under key, or null where it keeps nothing or cannot be read. */
export function persisted(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

/** persist keeps value under key in localStorage, or forgets the key for null. It is false where the storage is full. */
export function persist(key: string, value: string | null): boolean {
  try {
    if (value === null) {
      localStorage.removeItem(key);
    } else {
      localStorage.setItem(key, value);
    }
    return true;
  } catch {
    return false;
  }
}

/** usePersistedNumber keeps a numeric preference, such as a split position, in localStorage. */
export function usePersistedNumber(
  key: string,
  fallback: number,
): [number, (value: number) => void] {
  const [value, setValue] = useState<number>(() => {
    const raw = persisted(key);
    const parsed = raw === null ? NaN : Number(raw);
    return Number.isFinite(parsed) ? parsed : fallback;
  });
  const set = useCallback(
    (next: number) => {
      setValue(next);
      persist(key, String(next));
    },
    [key],
  );
  return [value, set];
}
