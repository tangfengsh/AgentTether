import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { APIError, errorMessage, type Session } from "./api";

export const sessionPreviewSize = 10;
type Page = { items: Session[]; more: boolean };
type Pages = { first: Page; older?: { items: Session[]; cursor?: Session; more: boolean } };

function combine(...pages: Session[][]) {
  return [...new Map(pages.flat().map((item) => [item.id, item])).values()]
    .sort((a, b) => b.updatedAt - a.updatedAt || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
}

export function useSessionPreview(read: (before: Session, signal: AbortSignal) => Promise<Page>, onExpired: () => void, scope?: string) {
  const [pages, setPages] = useState<Pages>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const pending = useRef<AbortController | null>(null);
  useEffect(() => {
    setPages(undefined);
    setLoading(false);
    setError("");
    return () => { pending.current?.abort(); pending.current = null; };
  }, [scope]);

  const updateFirst = useCallback((first: Page) => {
    setPages((previous) => {
      if (previous && JSON.stringify(previous.first) === JSON.stringify(first)) return previous;
      // Keep rows from the previous head when live activity pushes them out of the first page.
      const older = previous?.older;
      return { first, older: older && { ...older, items: combine(older.items, previous.first.items) } };
    });
  }, []);

  const more = pages?.older?.more ?? pages?.first.more ?? false;
  const cursor = pages?.older?.cursor ?? pages?.first.items.at(-1);
  const loadMore = async () => {
    if (!pages || !cursor || !more || pending.current) return;
    const request = new AbortController();
    const first = pages.first;
    pending.current = request;
    setLoading(true);
    setError("");
    try {
      const result = await read(cursor, request.signal);
      if (request.signal.aborted) return;
      setPages((previous) => previous && ({
        first: previous.first,
        older: {
          items: combine(previous.older?.items ?? [], first.items, result.items),
          cursor: result.items.at(-1) ?? cursor,
          more: result.more,
        },
      }));
    } catch (reason) {
      if (request.signal.aborted) return;
      if (reason instanceof APIError && reason.status === 401) onExpired();
      else setError(errorMessage(reason));
    } finally {
      if (pending.current === request) pending.current = null;
      if (!request.signal.aborted) setLoading(false);
    }
  };

  const items = useMemo(() => pages?.older ? combine(pages.older.items, pages.first.items) : pages?.first.items, [pages]);
  return { first: pages?.first.items, items, more, loading, error, updateFirst, loadMore };
}
