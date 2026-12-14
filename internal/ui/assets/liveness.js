// How the page judges a live stream and how it continues one. The server sends a ping event every 15 s, so a stream quiet for longer than
// STALE_SECONDS is gone (half-open TCP after sleep or a network change): the browser alone never notices. Pure, for jstest.

export const STALE_SECONDS = 35;

// quietSeconds is how long a stream has said nothing: since its last message, or since it was opened when that is later,
// so a stream just reopened is not judged by the silence of the one before. Times are in ms.
export function quietSeconds(now, lastMessage, openedAt) {
  return (now - Math.max(lastMessage, openedAt)) / 1000;
}

// staleStep is what a tick does about a stream quiet for quiet seconds: "" keeps it, "reopen" replaces it the first time
// it is quiet past STALE_SECONDS, "give up" is for the reopened stream that is quiet again.
export function staleStep(quiet, reopened) {
  if (quiet <= STALE_SECONDS) return "";
  return reopened ? "give up" : "reopen";
}

// RESUME_SECONDS is how long a stream may have been down and still continue from its cursor: the server replays the
// events and requests written since, a page's whole history is not fetched again. A longer outage replays too much and
// has a gap in the live samples, which the stream does not replay, so the page reads its history again.
export const RESUME_SECONDS = 60;

// resumeFrom is the cursor a reopened stream continues from, or "" when it opens at the newest rows and the page fetches
// its data again. downSince is when the stream stopped (ms, 0 when it did not); cursor is "" until a fetch has been shown.
// unsynced is true while the page owes a fetch (a resync whose snapshot was not shown yet): the cursor then already covers
// held messages the page never drew, so continuing from it would skip the rows written meanwhile.
export function resumeFrom(cursor, downSince, now, unsynced = false) {
  if (unsynced || !cursor || !downSince || (now - downSince) / 1000 > RESUME_SECONDS) return "";
  return cursor;
}

// needsLoad is whether the Fleet view must load a Host again when the page is shown after being hidden: a Host that was
// ok or still loading when its stream was closed has no stream now (a load that finished while hidden opens none).
export function needsLoad(state, hasStream) {
  return (state === "ok" || state === "loading") && !hasStream;
}

function cursorParts(c) {
  const [e, r] = String(c || "").split(".");
  return [Number(e) || 0, Number(r) || 0];
}

// mergeCursor is the cursor ("EVENT.REQUEST", the newest event and request ids seen) that covers both a and b.
export function mergeCursor(a, b) {
  const [ae, ar] = cursorParts(a);
  const [be, br] = cursorParts(b);
  return `${Math.max(ae, be)}.${Math.max(ar, br)}`;
}

// rowsCursor is the cursor covering the events and requests (stored rows with an id) a fetch returned.
export function rowsCursor(events, requests) {
  return `${events.reduce((m, e) => Math.max(m, e.id), 0)}.${requests.reduce((m, r) => Math.max(m, r.id), 0)}`;
}

// createHold makes the queue that keeps a new stream's messages back while the page fetches its data: start() begins
// holding, run(fn) calls fn at once or, while holding, queues it, release() calls the queued ones in order and stops
// holding, and drop() discards them. Messages written between the fetch and the open are in both the fetch and the
// stream, and the page ignores a row it has (one row per id), so running them after the fetch loses none and shows none twice.
export function createHold() {
  let queue = null;
  return {
    active: () => queue !== null,
    start() {
      queue = [];
    },
    drop() {
      queue = null;
    },
    run(fn) {
      if (queue) queue.push(fn);
      else fn();
    },
    release() {
      const held = queue || [];
      queue = null;
      for (const fn of held) fn();
    },
  };
}
