// Per read, including response decoding. Retry delays are separate.
export const hubReadTimeoutMs = 60_000;

export class RequestTimeoutError extends Error {
  constructor() {
    super("Hub 请求超时");
    this.name = "RequestTimeoutError";
  }
}

export async function timedRequest<T>(signal: AbortSignal, milliseconds: number, run: (signal: AbortSignal) => Promise<T>) {
  const request = new AbortController();
  const stop = () => request.abort();
  if (signal.aborted) stop();
  else signal.addEventListener("abort", stop, { once: true });
  let timedOut = false;
  const timer = setTimeout(() => {
    timedOut = true;
    stop();
  }, milliseconds);
  try {
    return await run(request.signal);
  } catch (error) {
    if (timedOut && !signal.aborted) throw new RequestTimeoutError();
    throw error;
  } finally {
    clearTimeout(timer);
    signal.removeEventListener("abort", stop);
  }
}
