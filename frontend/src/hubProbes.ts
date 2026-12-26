// Only for the read-only profile request against already paired addresses.
// Give the preferred Hub a head start and cancel the losing probes.
export function probeHubs<T>(
  origins: string[],
  read: (origin: string, signal: AbortSignal) => Promise<T>,
  failed: (errors: unknown[]) => unknown,
  parent?: AbortSignal,
  delay = 500
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const probes = new AbortController();
    const failures: unknown[] = [];
    let index = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    function stop() {
      clearTimeout(timer);
      parent?.removeEventListener("abort", cancel);
      probes.abort();
    }
    function cancel() {
      stop();
      reject(new Error("Hub request cancelled"));
    }
    function start() {
      clearTimeout(timer);
      if (probes.signal.aborted || index >= origins.length) return;
      const origin = origins[index++]!;
      if (index < origins.length) timer = setTimeout(start, delay);
      void read(origin, probes.signal).then(
        (result) => {
          if (probes.signal.aborted) return;
          stop();
          resolve(result);
        },
        (error) => {
          if (probes.signal.aborted) return;
          failures.push(error);
          if (failures.length === origins.length) {
            stop();
            reject(failed(failures));
          } else start();
        }
      );
    }
    if (parent?.aborted) return cancel();
    if (!origins.length) return reject(failed([]));
    parent?.addEventListener("abort", cancel, { once: true });
    start();
  });
}
