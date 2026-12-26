const prefix = "agenttether.library.v1.";
export function readLocal<T>(key: string): T | undefined {
  const raw = localStorage.getItem(prefix + key);
  return raw ? JSON.parse(raw) : undefined;
}
export function writeLocal(key: string, value: unknown) {
  if (value === undefined) localStorage.removeItem(prefix + key);
  else localStorage.setItem(prefix + key, JSON.stringify(value));
}
export function watchLocal(key: string, reload: () => void) {
  const listener = (event: StorageEvent) => {
    if (event.key === prefix + key) reload();
  };
  window.addEventListener("storage", listener);
  return () => window.removeEventListener("storage", listener);
}
export async function withStoreLock(key: string, run: () => void) {
  if (navigator.locks) await navigator.locks.request(prefix + key, run);
  else run();
}
