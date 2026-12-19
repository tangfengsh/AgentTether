type Page =
  | { kind: "recent" | "acceptances"; space?: string }
  | { kind: "summary" | "timeline"; session: string };
type Socket = Pick<WebSocket, "send">;
type Pending = {
  page: Page;
  socket?: Socket;
  accept: (value: unknown) => void;
};

// One instance per authenticated API. A slow GET can reuse an independent
// connection to the same standby, even if that socket became ready late.
// Nothing here retries a mutation, changes the origin or extends a deadline.
export class LivePages {
  private socket?: Socket;
  private next = 0;
  private pending = new Map<number, Pending>();

  connect(socket: Socket) {
    this.socket = socket;
    for (const [id, pending] of this.pending) this.send(id, pending);
  }

  disconnect(socket: Socket) {
    if (this.socket === socket) this.socket = undefined;
    for (const [id, pending] of this.pending) {
      if (pending.socket === socket) this.pending.delete(id);
    }
  }

  private send(id: number, pending: Pending) {
    if (!this.socket || pending.socket) return;
    pending.socket = this.socket;
    try { this.socket.send(JSON.stringify({ page: { id, ...pending.page } })); }
    catch { this.pending.delete(id); }
  }

  receive(socket: Socket, frame: { id: number; kind: string; data: unknown }) {
    const pending = this.pending.get(frame.id);
    if (!pending || socket !== this.socket || pending.socket !== socket || frame.kind !== pending.page.kind) return;
    const { page } = pending;
    const data = frame.data as { id?: string; events?: unknown; through?: number } | null;
    if (page.kind === "summary" ? data?.id !== page.session :
      page.kind === "timeline" ? !Array.isArray(data?.events) || !Number.isSafeInteger(data?.through) :
        !Array.isArray(data)) return;
    pending.accept(frame.data);
  }

  read<T>(page: Page, parent: AbortSignal | undefined, http: (signal?: AbortSignal) => Promise<T>, delay = 3000): Promise<T> {
    if (!parent || parent.aborted) return http(parent);
    const id = ++this.next;
    const request = new AbortController();
    return new Promise<T>((resolve, reject) => {
      const clear = () => {
        clearTimeout(timer);
        this.pending.delete(id);
        parent.removeEventListener("abort", abort);
      };
      const abort = () => {
        clear();
        reject(parent.reason ?? Object.assign(new Error("Request cancelled"), { name: "AbortError" }));
        request.abort();
      };
      const timer = setTimeout(() => {
        if (this.pending.size >= 8) return;
        const pending: Pending = { page, accept: (value) => {
          clear();
          resolve(value as T);
          request.abort();
        } };
        this.pending.set(id, pending);
        this.send(id, pending);
      }, delay);
      parent.addEventListener("abort", abort, { once: true });
      http(request.signal).then(
        value => { clear(); resolve(value); },
        error => { clear(); reject(error); },
      );
    });
  }
}
