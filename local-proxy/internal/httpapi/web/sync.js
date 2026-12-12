import { historyRows, missingOutcome } from "./messages.js";

// Only the newest turn needs a full comparison. A second client can append turns
// or finish the last one. Older pages, text selections and copy controls stay
// intact; tool outputs and images are not retained for change detection.
function stamp(turn) {
  const messages = (turn.items || []).flatMap(item => {
    if (item.type === "agentMessage") return [item.text];
    if (item.type === "userMessage") return [item.content?.filter(b => b.type === "text").map(b => b.text)];
    return [];
  });
  return JSON.stringify([turn.status, turn.completedAt, turn.errorCode, turn.error?.message, messages]);
}

// A live cursor can overlap an earlier page when the history changes.
function unseen(turns, ids) {
  return turns.filter(turn => {
    if (!turn.id) return true;
    if (ids.has(turn.id)) return false;
    ids.add(turn.id);
    return true;
  });
}

export function transcript(log, scroll) {
  let latest;
  const rendered = new Set();
  const replays = new Map();
  const local = [];
  function append(session, turns) {
    const [last, ...older] = unseen(turns, rendered);
    if (!last) return;
    log.querySelector(":scope > p")?.remove();
    if (older.length) log.append(historyRows(session, older));
    const rows = historyRows(session, [last]);
    latest = {
      id: last.id, stamp: stamp(last), nodes: [...rows.childNodes],
      running: last.status === "inProgress" || missingOutcome(session, last),
    };
    log.append(rows);
  }
  return {
    reset(session, turns = []) {
      latest = null;
      rendered.clear();
      replays.clear();
      local.length = 0;
      log.replaceChildren();
      append(session, turns);
    },
    prepend(session, turns) {
      for (const { id } of turns) {
        for (const node of replays.get(id) || []) node.remove();
        replays.delete(id);
      }
      log.prepend(historyRows(session, unseen(turns, rendered)));
    },
    submitted(id, nodes) {
      // A DSH retry can replay a turn we already saw in progress. Replace
      // that provisional rendering and wait for the same ID to finish.
      if (id && latest?.id === id) {
        for (const node of latest.nodes) node.remove();
        latest = { id, nodes, replay: true };
        return;
      }
      // DSH IDs use the turn/start sequence. An old result can be replayed
      // even after newer turns. Retain it until its original page is loaded.
      if (/^dsh-\d+$/.test(id) && /^dsh-\d+$/.test(latest?.id) &&
          BigInt(id.slice(4)) < BigInt(latest.id.slice(4))) {
        if (rendered.has(id) || replays.has(id)) {
          for (const node of nodes) node.remove();
        } else {
          replays.set(id, nodes);
        }
        return;
      }
      // Keep the history anchor in case another client also added turns.
      local.push({ id, nodes });
    },
    get running() { return !!latest?.running; },
    get pending() { return local.length > 0 || !!latest?.replay; },
    async refresh(session, page, readPage, setCursor) {
      const fetched = new Set();
      const turns = unseen(page.turns, fetched);
      const anchor = latest?.id || local[0]?.id;
      if (!turns.length && !anchor) return;
      const seen = new Set();
      let overlap = anchor ? turns.findIndex(t => t.id === anchor) : turns.length;
      // A tab may have been hidden through many turns. Bridge the gap before
      // showing new messages, so the visible timeline stays contiguous.
      while (overlap < 0 && page.nextCursor && !seen.has(page.nextCursor)) {
        seen.add(page.nextCursor);
        page = await readPage("?" + new URLSearchParams({ cursor: page.nextCursor }));
        turns.push(...unseen(page.turns, fetched));
        if (fetched.has(anchor)) overlap = turns.findIndex(t => t.id === anchor);
      }
      if (overlap < 0 && page.nextCursor) return;
      const pinned = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 80;
      const newest = !latest || overlap < 0 ? turns : turns.slice(0, overlap);
      const hadLocal = local.length > 0;
      if (hadLocal) {
        const completed = new Set(newest.filter(t => t.status === "completed").map(t => t.id));
        // A just-completed local turn may take time to reach the reader.
        // Codex can also revert it. Require two snapshots at least one idle
        // interval apart before accepting its absence as a rollback.
        let waiting = false;
        for (const entry of local) {
          if (!entry.id || completed.has(entry.id)) continue;
          if (session.agent !== "codex" || fetched.has(entry.id)) {
            entry.missingSince = undefined;
            waiting = true;
          } else {
            entry.missingSince ??= Date.now();
            if (Date.now() - entry.missingSince < 8000) waiting = true;
          }
        }
        if (waiting) return;
      }
      if (overlap < 0) {
        // Rebuild after a native rollback only with a complete history
        // and after all locally submitted turns are accounted for.
        if (latest?.replay) return;
        setCursor(null);
        this.reset(session, turns);
        if (pinned) scroll.scrollTop = scroll.scrollHeight;
        return { turns, changed: true };
      }
      if (latest?.replay && turns[overlap].status !== "completed") return;
      if (!latest) setCursor(page.nextCursor);
      for (const entry of local) {
        for (const node of entry.nodes) node.remove();
      }
      local.length = 0;
      const changed = latest && stamp(turns[overlap]) !== latest.stamp;
      if (!changed && !newest.length) return { turns, changed: hadLocal };
      if (changed) {
        rendered.delete(latest.id);
        for (const node of latest.nodes) node.remove();
        newest.push(turns[overlap]);
      }
      append(session, newest);
      if (pinned) scroll.scrollTop = scroll.scrollHeight;
      return { turns, changed: true };
    },
  };
}

// Passive checks must never disable the composer or race a foreground action.
// Schedule after completion, so a slow native reader cannot pile up requests.
export function foregroundSync({ enabled, interval, refresh, status }) {
  let timer, task, failures = 0;
  function stop() {
    clearTimeout(timer);
    timer = null;
    task?.abort();
    task = null;
    failures = 0;
  }
  function schedule() {
    if (!enabled() || document.hidden) return stop();
    if (timer || task) return;
    const delay = failures ? Math.min(60000, 8000 * 2 ** failures) : interval();
    timer = setTimeout(() => run(false), delay);
  }
  async function run(immediate) {
    timer = null;
    if (!enabled() || task || document.hidden) return;
    const controller = new AbortController();
    task = controller;
    const deadline = setTimeout(() => controller.abort(), 20000);
    try {
      await refresh(controller.signal, immediate);
      if (task !== controller) return;
      failures = 0;
      status("已连接");
    } catch {
      if (task !== controller) return;
      failures++;
      status("同步重试中");
    } finally {
      clearTimeout(deadline);
      if (task === controller) {
        task = null;
        schedule();
      }
    }
  }
  function resume() {
    stop();
    if (!document.hidden) run(true);
  }
  document.addEventListener("visibilitychange", resume);
  window.addEventListener("online", resume);
  window.addEventListener("pagehide", stop);
  window.addEventListener("pageshow", event => { if (event.persisted) resume(); });
  return { stop, schedule };
}
