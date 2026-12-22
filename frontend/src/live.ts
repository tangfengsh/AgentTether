import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { APIError, errorMessage, type API, type TimelineEvent, type TimelinePage } from "./api";
import { hubReadTimeoutMs, RequestTimeoutError, timedRequest } from "./requestTimeout";

export type ReadSource = "sessions" | "acceptances" | "summary" | "timeline";
export type ReadHealth = (source: ReadSource, healthy: boolean) => void;

export function temporaryReadFailure(error: unknown) {
  return error instanceof RequestTimeoutError || error instanceof TypeError ||
    error instanceof APIError && (error.status === 408 || error.status >= 500);
}

type Status = "connecting" | "live" | "offline";
type OrderKey = Pick<TimelineEvent, "createdAt" | "seq">;
type Subscribe = (api: API, sessionId: string, after: () => number, receive: (events: TimelineEvent[]) => void) => () => void;
type OverviewListener = (sections: string[]) => void;
export type HubLive = { watchOverview?: (fn: OverviewListener) => () => void; status: Status; connectedAt?: number; subscribe: Subscribe };

type Subscription = {
  number: number;
  api: API;
  sessionId: string;
  after: () => number;
  receive: (events: TimelineEvent[]) => void;
};

const liveIdleTimeout = 24_000;

export function useHubLive(api: API | null, active: boolean, expired: () => void): HubLive | undefined {
  const overview = useRef<OverviewListener | undefined>(undefined);
  const watchOverview = useCallback((fn: OverviewListener) => {
    overview.current = fn;
    return () => { if (overview.current === fn) overview.current = undefined; };
  }, []);
  const [connection, setConnection] = useState<{ api: API; overview?: boolean; status: Status; connectedAt?: number }>();
  const subscription = useRef<Subscription | null>(null);
  const generation = useRef(0);
  const sendSubscription = useRef<() => void>(undefined);
  const resume = useRef<() => void>(undefined);
  const foreground = useRef(active);
  const notifyExpired = useRef(expired);
  foreground.current = active;
  notifyExpired.current = expired;

  const subscribe = useCallback<Subscribe>((source, sessionId, after, receive) => {
    const current = { number: ++generation.current, api: source, sessionId, after, receive };
    subscription.current = current;
    sendSubscription.current?.();
    return () => {
      if (subscription.current !== current) return;
      subscription.current = null;
      ++generation.current;
      sendSubscription.current?.();
    };
  }, []);

  useEffect(() => {
    if (!api) return;
    const request = new AbortController();
    let socket: WebSocket | null = null;
    let ticketPending = false;
    let ready = false;
    let lastFrame = 0;
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    let watchdog: ReturnType<typeof setTimeout> | undefined;
    let delay = 450;
    const status = (value: Status, overview = false) => setConnection({ api, status: value, overview, connectedAt: value === "live" ? Date.now() : undefined });
    status("connecting");

    const guard = (current: WebSocket, timeout: number) => {
      clearTimeout(watchdog);
      watchdog = setTimeout(() => disconnect(current), timeout);
    };
    sendSubscription.current = () => {
      if (!ready || socket?.readyState !== WebSocket.OPEN) return;
      const current = subscription.current;
      socket.send(JSON.stringify(current?.api === api
        ? { subscription: current.number, sessionId: current.sessionId, after: current.after() }
        : { subscription: ++generation.current, sessionId: "" }));
    };
    const retry = () => {
      if (request.signal.aborted) return;
      status("offline");
      if (foreground.current) {
        retryTimer = setTimeout(() => void connect(), delay);
        delay = Math.min(delay * 2, 6000);
      }
    };
    const disconnect = (current: WebSocket) => {
      if (current !== socket) return;
      clearTimeout(watchdog);
      current.onopen = null;
      api.livePages.disconnect(current);
      ready = false;
      socket = null;
      current.close();
      retry();
    };
    const connect = async () => {
      clearTimeout(retryTimer);
      if (request.signal.aborted || !foreground.current || socket || ticketPending) return;
      ticketPending = true;
      try {
        const { ticket } = await timedRequest(request.signal, 8000, (signal) => api.liveTicket(signal));
        if (request.signal.aborted) return;
        const url = new URL("/v1/app/live", api.origin);
        url.protocol = "wss:";
        const current = new WebSocket(url.toString());
        socket = current;
        lastFrame = Date.now();
        guard(current, 12_000);
        current.onopen = () => current.send(JSON.stringify({ ticket, app: true }));
        current.onmessage = (event) => {
          if (request.signal.aborted || current !== socket) return;
          try {
            const frame = JSON.parse(event.data);
            if (frame.type === "ready") {
              ready = true;
              delay = 450;
              status("live", frame.overview === true);
              if (frame.pageReads === true) api.livePages.connect(current);
              if (subscription.current?.api === api) sendSubscription.current?.();
            }
            if (ready && frame.type === "page") api.livePages.receive(current, frame);
            if (ready && frame.type === "overview" && Array.isArray(frame.changed)) overview.current?.(frame.changed);
            const selected = subscription.current;
            if (ready && frame.type === "events" && selected?.api === api &&
                frame.subscription === selected.number && Array.isArray(frame.events)) {
              selected.receive(frame.events);
            }
            lastFrame = Date.now();
            guard(current, liveIdleTimeout);
          } catch { disconnect(current); }
        };
        current.onerror = current.onclose = () => disconnect(current);
      } catch (error) {
        if (request.signal.aborted) return;
        if (error instanceof APIError && error.status === 401) notifyExpired.current();
        else retry();
      } finally { ticketPending = false; }
    };
    const wake = () => {
      if (!foreground.current) return;
      if (socket && Date.now() - lastFrame >= liveIdleTimeout) {
        disconnect(socket);
      } else if (!socket) {
        delay = 450;
        void connect();
      }
    };
    resume.current = wake;
    if (typeof document !== "undefined") {
      window.addEventListener("online", wake);
      window.addEventListener("pageshow", wake);
      window.addEventListener("focus", wake);
    }
    void connect();
    return () => {
      request.abort();
      clearTimeout(retryTimer);
      clearTimeout(watchdog);
      sendSubscription.current = undefined;
      resume.current = undefined;
      if (typeof document !== "undefined") {
        window.removeEventListener("online", wake);
        window.removeEventListener("pageshow", wake);
        window.removeEventListener("focus", wake);
      }
      if (socket) {
        api.livePages.disconnect(socket);
        socket.onopen = socket.onclose = socket.onmessage = socket.onerror = null;
        socket.close();
      }
    };
  }, [api]);

  useEffect(() => { if (active) resume.current?.(); }, [active]);
  if (!api) return undefined;
  return connection?.api === api
    ? { status: connection.status, connectedAt: connection.connectedAt, subscribe, watchOverview: connection.overview ? watchOverview : undefined }
    : { status: "connecting", subscribe };
}

function compareEvents(left: OrderKey, right: OrderKey, byTime: boolean) {
  return (byTime ? (left.createdAt ?? 0) - (right.createdAt ?? 0) : 0) || left.seq - right.seq;
}

function mergeEvents(existing: TimelineEvent[], incoming: TimelineEvent[], byTime: boolean) {
  const merged = new Map(existing.map((event) => [event.seq, event]));
  for (const event of incoming) merged.set(event.seq, event);
  return [...merged.values()].sort((a, b) => compareEvents(a, b, byTime));
}

export function useTimeline(api: API, id: string, active: boolean, expired: () => void, hubLive?: HubLive, onReadHealth?: ReadHealth) {
  const manual = id.startsWith("s-");
  const snapshot = useRef<TimelinePage | null>(null);
  const [page, setPage] = useState<TimelinePage | null>(null);
  const [status, setStatus] = useState<Status>("connecting");
  const [slowSince, setSlowSince] = useState<number>();
  const [loadFailed, setLoadFailed] = useState(false);
  const [revision, setRevision] = useState(0);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [olderError, setOlderError] = useState("");
  const olderRequest = useRef<AbortController | null>(null);
  const notifyExpired = useRef(expired);
  notifyExpired.current = expired;
  const subscribe = hubLive?.subscribe;

  const publish = useCallback((next: TimelinePage) => {
    snapshot.current = next;
    setPage(next);
  }, []);

  useEffect(() => {
    snapshot.current = null;
    setPage(null);
    setLoadFailed(false);
    setLoadingOlder(false);
    setOlderError("");
    return () => {
      olderRequest.current?.abort();
      olderRequest.current = null;
    };
  }, [api, id]);

  const loadOlder = useCallback(async (beforePrepend: () => void) => {
    const before = snapshot.current?.before;
    if (!before || olderRequest.current) return;
    const request = new AbortController();
    olderRequest.current = request;
    setLoadingOlder(true);
    setOlderError("");
    try {
      const older = await timedRequest(request.signal, hubReadTimeoutMs, (signal) => api.timeline(id, before, signal));
      const current = snapshot.current;
      if (request.signal.aborted || !current) return;
      beforePrepend();
      publish({ ...current, before: older.before, events: mergeEvents(current.events, older.events, manual || !!current.byTime) });
    } catch (error) {
      if (request.signal.aborted) return;
      if (error instanceof APIError && error.status === 401) notifyExpired.current();
      else setOlderError(errorMessage(error));
    } finally {
      if (olderRequest.current === request) {
        olderRequest.current = null;
        setLoadingOlder(false);
      }
    }
  }, [api, id, manual, publish]);

  useEffect(() => {
    if (!active) { setStatus("offline"); return; }

    const request = new AbortController();
    let socket: WebSocket | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let watchdog: ReturnType<typeof setTimeout> | undefined;
    let unsubscribe: (() => void) | undefined;
    let delay = 450;
    const merge = (events: TimelineEvent[]) => {
      const current = snapshot.current;
      if (!current) return;
      const fresh = events.filter((event) => Number.isSafeInteger(event.seq) && event.seq > current.through);
      const last = fresh.at(-1);
      if (!last) return;
      publish({ ...current, through: last.seq, events: mergeEvents(current.events, fresh, manual || !!current.byTime) });
    };
    const guard = (current: WebSocket, milliseconds: number) => {
      if (watchdog) clearTimeout(watchdog);
      watchdog = setTimeout(() => current.close(), milliseconds);
    };
    const retry = () => {
      if (request.signal.aborted) return;
      if (!subscribe) setStatus("offline");
      timer = setTimeout(() => void connect(), delay);
      delay = Math.min(delay * 2, 6000);
    };
    const connect = async () => {
      if (request.signal.aborted) return;
      if (!subscribe && !api.workspace) setStatus("connecting");
      try {
        if (!snapshot.current) {
          const started = Date.now();
          setSlowSince(undefined);
          const slow = setTimeout(() => setSlowSince(started), 3000);
          const newest = await timedRequest(request.signal, hubReadTimeoutMs, (signal) => api.timeline(id, undefined, signal))
            .finally(() => {
              clearTimeout(slow);
              if (!request.signal.aborted) setSlowSince(undefined);
            });
          if (request.signal.aborted) return;
          publish(newest);
          onReadHealth?.("timeline", true);
          setLoadFailed(false);
        }
        if (api.workspace) {
          // Every batch is authorized against the current member grant. The
          // owner live ticket would cover sessions outside this workspace.
          const after = snapshot.current?.through ?? 0;
          const updates = await timedRequest(request.signal, hubReadTimeoutMs, (signal) => api.memberUpdates(id, after, signal));
          if (request.signal.aborted) return;
          merge(updates);
          setStatus("live");
          delay = 450;
          timer = setTimeout(() => void connect(), updates.length >= 100 ? 0 : 1500);
          return;
        }
        if (subscribe) {
          unsubscribe = subscribe(api, id, () => snapshot.current?.through ?? 0, merge);
          return;
        }
        const { ticket } = await timedRequest(request.signal, 6000, (signal) => api.liveTicket(signal));
        if (request.signal.aborted) return;
        const url = new URL("/v1/app/live", api.origin);
        url.protocol = "wss:";
        const current = new WebSocket(url.toString());
        socket = current;
        guard(current, 9000);
        current.onopen = () => current.send(JSON.stringify({ ticket, sessionId: id, after: snapshot.current?.through ?? 0 }));
        current.onmessage = (event) => {
          if (request.signal.aborted || current !== socket) return;
          guard(current, 12_000);
          try {
            const frame = JSON.parse(event.data);
            if (frame.type === "ready") { delay = 450; setStatus("live"); }
            if (frame.type === "events" && Array.isArray(frame.events)) merge(frame.events);
          } catch { current.close(); }
        };
        current.onerror = () => current.close();
        current.onclose = () => {
          if (watchdog) clearTimeout(watchdog);
          if (current === socket) { socket = null; retry(); }
        };
      } catch (error) {
        if (request.signal.aborted) return;
        if (error instanceof APIError && error.status === 401) { notifyExpired.current(); return; }
        if (api.workspace && error instanceof APIError && error.status === 403) {
          snapshot.current = null;
          setPage(null);
        }
        if (!snapshot.current) {
          setLoadFailed(true);
          onReadHealth?.("timeline", !temporaryReadFailure(error));
        }
        retry();
      }
    };
    void connect();
    return () => {
      request.abort();
      onReadHealth?.("timeline", true);
      if (timer) clearTimeout(timer);
      if (watchdog) clearTimeout(watchdog);
      if (socket) { socket.onclose = null; socket.close(); }
      unsubscribe?.();
    };
  }, [api, id, active, manual, publish, revision, subscribe, onReadHealth]);

  const items = useMemo(() => {
    if (!page) return [];
    const before = page.before;
    // Keep late observations below the loaded range until the reader pages back to them.
    return before ? page.events.filter((event) => compareEvents(event, before, manual || !!page.byTime) >= 0) : page.events;
  }, [page, manual]);
  return { items, latestModel: page?.latestModel, status: hubLive?.status ?? status, loaded: page !== null, loadFailed, slowSince,
    retryLoad: () => { setLoadFailed(false); setRevision((value) => value + 1); },
    hasOlder: !!page?.before, loadingOlder, olderError, loadOlder };
}
