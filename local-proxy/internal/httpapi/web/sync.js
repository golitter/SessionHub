import { historyRows, missingOutcome } from "./messages.js";

// Keep just the newest turn as an anchor. A second client can append turns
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

export function transcript(log, scroll) {
  let latest;
  function append(session, turns) {
    const [last, ...older] = turns;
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
      log.replaceChildren();
      append(session, turns);
    },
    submitted(id, nodes) {
      // Never drop a completed local answer if the next read still sees
      // the previous on-disk snapshot.
      latest = { id, nodes };
    },
    get running() { return !!latest?.running; },
    async refresh(session, readPage, setCursor) {
      let page = await readPage("?limit=3");
      const turns = [...page.turns];
      if (!turns.length) return false;
      if (!latest) setCursor(page.nextCursor);
      const seen = new Set();
      let overlap = latest ? turns.findIndex(t => t.id === latest.id) : turns.length;
      // A tab may have been hidden through many turns. Bridge the gap before
      // showing new messages, so the visible timeline stays contiguous.
      while (overlap < 0 && page.nextCursor && !seen.has(page.nextCursor)) {
        seen.add(page.nextCursor);
        page = await readPage("?" + new URLSearchParams({ cursor: page.nextCursor }));
        turns.push(...page.turns);
        overlap = turns.findIndex(t => t.id === latest.id);
      }
      if (overlap < 0) return false;
      const newest = turns.slice(0, overlap);
      const changed = latest && stamp(turns[overlap]) !== latest.stamp;
      if (!changed && !newest.length) return false;
      const pinned = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 80;
      if (changed) {
        for (const node of latest.nodes) node.remove();
        newest.push(turns[overlap]);
      }
      append(session, newest);
      if (pinned) scroll.scrollTop = scroll.scrollHeight;
      return true;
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
