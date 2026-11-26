// Live updates for the node-served pages.
//
// The node streams finalized blocks, transaction receipts, and channel
// messages as Server-Sent Events. EventSource reconnects on its own and
// resumes from Last-Event-ID, so this module adds only what the browser does
// not: a three-state signal the page can show.
//
//   live          an event arrived within staleAfter
//   reconnecting  the connection dropped; the browser is retrying
//   stale         nothing arrived for longer than staleAfter, connected or not
//
// The transaction stream also carries a heartbeat when blocks finalize, so a
// quiet but healthy chain stays live.
//
// A halted chain and a broken proxy both look stale, which is the honest
// reading: the page is no longer current.
const DEFAULT_STALE_MS = 30000;
const NAMES = ["block", "transaction", "message", "cursor_expired", "heartbeat"];

export function follow(path, handlers = {}, options = {}) {
  const Source = options.EventSource ?? globalThis.EventSource;
  if (!Source) throw new Error("live: EventSource is unavailable");
  const now = options.now ?? Date.now;
  const staleAfter = options.staleAfter ?? DEFAULT_STALE_MS;
  const interval = options.interval ?? Math.max(1000, Math.min(5000, Math.floor(staleAfter / 2)));

  let source = null;
  let state = "connecting";
  let last = now();
  let closed = false;

  function set(next) {
    if (closed || state === next) return;
    state = next;
    handlers.onState?.(next);
  }

  source = new Source(path);
  source.onopen = () => {
    last = now();
    set("live");
  };
  source.onerror = () => set("reconnecting");
  for (const name of NAMES) {
    source.addEventListener(name, (event) => {
      last = now();
      set("live");
      // A heartbeat only proves the chain still moves; it carries no data
      // a page acts on.
      if (name === "heartbeat") return;
      let data;
      try {
        data = JSON.parse(event.data);
      } catch {
        return;
      }
      handlers.onEvent?.(name, data, event.lastEventId);
    });
  }

  const timer = setInterval(() => {
    if (now() - last > staleAfter) set("stale");
  }, interval);

  return {
    close() {
      closed = true;
      clearInterval(timer);
      source.close();
    },
    get state() {
      return state;
    },
  };
}
