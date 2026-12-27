// Only a deadline crosses tabs. Never put a bearer, session ID, topic or frame here.
const deadlines = new Map<string, number>();

export function delay(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    signal.throwIfAborted();
    const abort = () => { clearTimeout(timer); reject(signal.reason); };
    const timer = setTimeout(() => {
      signal.removeEventListener("abort", abort);
      resolve();
    }, ms);
    signal.addEventListener("abort", abort, { once: true });
  });
}

export function createGrantCoordinator(scope: string[], interval: number) {
  const key = "powerx:ws:next:" + JSON.stringify(scope);
  let shared = typeof navigator !== "undefined" && !!navigator.locks?.request;
  async function reserve(signal: AbortSignal, cooldown?: number) {
    const update = (storage?: Storage) => {
      const now = Date.now();
      const next = Math.max(deadlines.get(key) || 0, Number(storage?.getItem(key)) || 0);
      if (cooldown === undefined && next > now) return next - now;
      const until = Math.max(next, cooldown ?? now + interval);
      storage?.setItem(key, String(until));
      for (const [name, time] of deadlines) if (time <= now) deadlines.delete(name);
      deadlines.set(key, until);
      return 0;
    };
    signal.throwIfAborted();
    if (shared) {
      try {
        // Never hold a lock across a timer, HTTP or the lifetime of a tab.
        return await navigator.locks.request(key, { signal }, () => update(window.localStorage));
      } catch {
        signal.throwIfAborted();
        shared = false; // Storage denied or Web Locks unavailable in this frame.
      }
    }
    return update();
  }
  return {
    async acquire(signal: AbortSignal) {
      for (;;) {
        const wait = await reserve(signal);
        if (!wait) return;
        await delay(Math.min(wait, 60_000), signal);
      }
    },
    defer: (until: number, signal: AbortSignal) => reserve(signal, until),
  };
}
