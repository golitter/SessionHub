import { foregroundSync, transcript } from "./sync.js";
import { setupLogin, webHeaders } from "./login.js";
import { examples } from "./examples.js";
import { rememberSession, restoreSession } from "./position.js";
import { el, icon, agentName, missingOutcome, userMessage, assistant, readReply } from "./messages.js";

const $ = id => document.getElementById(id);
const mobile = matchMedia("(max-width: 800px)");
const search = $("search"), log = $("log"), scroll = $("scroll"), message = $("message");
const folded = new Set(), drafts = new Map(), queued = new Map();
let connected = false, configured = [], sessions = [], current, nextList, nextHistory;
let listing, reading, sending, queueTimer;
let missingSession = false, listedCount = 0;
const timeline = transcript(log, scroll);
const sync = foregroundSync({
  enabled: () => connected && !reading && !listing && !sending && !queued.has(current?.id),
  interval: () => !current || current.projectId ? 24000 : timeline.running ? 3000 : 8000,
  refresh: refreshVisible,
  status: text => { if ($("status").textContent !== text) $("status").textContent = text; },
});

function alertIn(node, text = "") {
  node.textContent = text;
  node.hidden = !text;
}

function action(node, glyph, label) {
  node.replaceChildren(icon(glyph));
  node.title = label;
  node.setAttribute("aria-label", label);
}

function folder(session) {
  return session.cwd?.split(/[\\/]/).filter(Boolean).pop() || session.cwd || "未指定目录";
}

function updated(session) {
  if (session.time) return session.time;
  if (!session.updatedAt) return "";
  const date = new Date(session.updatedAt * 1000);
  const options = date.toDateString() === new Date().toDateString()
    ? { hour: "2-digit", minute: "2-digit" } : { month: "numeric", day: "numeric" };
  return date.toLocaleString("zh-CN", options);
}

// Keep unsent project drafts outside the native session list and its pagination.
function projectDraft(project) {
  return {
    id: "draft:" + project.id, projectId: project.id, title: "新会话",
    cwd: project.cwd, agent: project.agent,
  };
}

function renderProjects(focusGroup) {
  const query = search.value.trim().toLowerCase();
  const groups = new Map();
  const available = new Map(configured.map(project => [project.cwd, project]));
  for (const project of configured) {
    if (!project.cwd.toLowerCase().includes(query)) continue;
    const draft = projectDraft(project);
    const visible = current?.id === draft.id || drafts.get(draft.id)?.text;
    groups.set(project.cwd, visible ? [draft] : []);
  }
  for (const s of sessions) {
    if (![s.title, s.cwd, s.id, s.agent].some(value => value?.toLowerCase().includes(query))) continue;
    if (!groups.has(s.cwd)) groups.set(s.cwd, []);
    groups.get(s.cwd).push(s);
  }
  const projects = document.createDocumentFragment();
  let restoreFocus;
  for (const [cwd, entries] of groups) {
    const project = available.get(cwd);
    const section = el("section");
    const head = el("div", "project-head");
    const heading = el("button", "project");
    heading.append(icon("folder"), el("span", "", project?.name || folder(entries[0])), icon("down"));
    heading.title = cwd;
    if (focusGroup === cwd) restoreFocus = heading;
    heading.setAttribute("aria-expanded", !folded.has(cwd));
    heading.onclick = () => {
      if (folded.has(cwd)) folded.delete(cwd);
      else folded.add(cwd);
      renderProjects(cwd);
    };
    head.append(heading);
    if (project) {
      const add = el("button", "icon");
      action(add, "plus", "在 " + project.name + " 新建会话");
      add.title = "在 " + project.cwd + " 新建会话";
      add.onclick = () => newSession(project);
      head.append(add);
    }
    section.append(head);
    if (!folded.has(cwd)) {
      for (const s of entries) {
        const row = el("button", "row");
        row.append(icon(s.projectId ? "compose" : "chat"), el("span", "", s.title || s.id),
          el("small", "", s.projectId ? "草稿" : updated(s)));
        if (s.projectId) row.setAttribute("aria-label", "继续编辑「" + project.name + "」的新会话");
        row.title = [s.title, agentName(s), s.cwd, !s.projectId && s.id].filter(Boolean).join(" · ");
        if (s.id === current?.id) row.setAttribute("aria-current", "true");
        row.onclick = () => {
          if (s.projectId) return newSession(project);
          if (mobile.matches) sidebar(false);
          if (s.id !== current?.id) select(s);
          $("conversation").focus({ preventScroll: true });
        };
        section.append(row);
      }
    }
    projects.append(section);
  }
  const collapsed = groups.size > 0 && [...groups.keys()].every(key => folded.has(key));
  action($("fold"), collapsed ? "expand" : "fold", collapsed ? "展开全部项目" : "折叠全部项目");
  $("fold").disabled = !groups.size;
  $("fold").onclick = () => {
    folded.clear();
    if (!collapsed) for (const key of groups.keys()) folded.add(key);
    renderProjects();
  };
  if (!groups.size) projects.append(el("p", "", query ? "没有匹配的会话" : "暂无会话"));
  $("projects").replaceChildren(projects);
  restoreFocus?.focus({ preventScroll: true });
  $("moreSessions").hidden = !nextList;
}

function sidebar(open) {
  const drawer = open && mobile.matches;
  document.body.classList.toggle("drawer", drawer);
  $("conversation").inert = drawer;
  if (!mobile.matches) document.body.classList.toggle("closed", !open);
  if (drawer) $("collapse").focus();
}

$("open").onclick = () => sidebar(true);
$("collapse").onclick = $("scrim").onclick = () => {
  sidebar(false);
  $("open").focus();
};
mobile.onchange = () => sidebar(!mobile.matches);
search.oninput = () => {
  folded.clear();
  renderProjects();
};
document.addEventListener("keydown", e => {
  if ($("dialog").open || document.body.classList.contains("locked")) return;
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
    e.preventDefault();
    sidebar(true);
    search.focus();
    search.select();
  }
  if (e.key === "Escape") {
    if (document.body.classList.contains("drawer")) $("collapse").click();
    else if (document.activeElement === search) search.blur();
  }
});
$("theme").onclick = () => {
  const dark = document.documentElement.classList.toggle("dark");
  document.querySelector('meta[name="theme-color"]').content = dark ? "#1b1d26" : "#ffffff";
  action($("theme"), dark ? "sun" : "moon", dark ? "切换浅色模式" : "切换深色模式");
};
$("guide").onclick = $("help").onclick = () => {
  $("dialogTitle").textContent = "连接" + $("proxy").textContent;
  $("details").hidden = $("chooseProject").hidden = true;
  $("instructions").hidden = false;
  $("dialog").showModal();
};
function renderDetails() {
  const dl = $("details").querySelector("dl");
  dl.replaceChildren();
  for (const [label, value] of [
    ["会话", current.title], ["助手", agentName(current)], ["工作目录", current.cwd],
    ["模型", current.agent === "codex" && !current.projectId && (current.model || "未知")],
    ["推理强度", current.agent === "codex" && !current.projectId && (current.reasoningEffort || "未知")],
    ["模型供应商", current.modelProvider],
    ["创建目录", current.originalCwd], ["会话 ID", connected && !current.projectId && current.id],
    ["最近更新", current.updatedAt && new Date(current.updatedAt * 1000).toLocaleString("zh-CN")],
  ]) {
    if (value) dl.append(el("dt", "", label), el("dd", "", value));
  }
}
$("info").onclick = () => {
  renderDetails();
  $("dialogTitle").textContent = connected ? "会话详情" : "示例会话详情";
  $("chooseProject").hidden = true;
  $("details").hidden = false;
  $("instructions").hidden = true;
  $("dialog").showModal();
};
$("close").onclick = () => $("dialog").close();
$("dialog").onclose = () => $("details").querySelector("dl").replaceChildren();

async function request(path, signal, body) {
  const headers = { ...webHeaders };
  if (body) headers["Content-Type"] = "application/json";
  const response = await fetch("/api/v1" + path, {
    method: body ? "POST" : "GET", headers, signal,
    body: body && JSON.stringify(body),
  });
  if (!response.ok) {
    const result = await response.json().catch(() => ({}));
    let reason = result.error || "请求失败，请稍后重试";
    if (response.status === 401 && connected && !signal.aborted) login.expired();
    if (response.status === 409) reason = path.startsWith("/projects/")
      ? "项目目录已变化或暂时不可用，请检查代理配置。"
      : "会话被占用。请等当前回复结束，或关闭占用它的应用后重试";
    if (response.status === 404 && path.startsWith("/projects/")) reason = "项目已不在配置列表中，请刷新页面核对。";
    const error = new Error(reason);
    error.status = response.status;
    if (response.status === 409 && result.code === "active_writer") error.offer = result.requestId;
    throw error;
  }
  return body ? response : response.json();
}

function failure(error) {
  if (error.message === "DSH turn has no assistant reply") return noReply;
  if (error instanceof TypeError) return "无法连接代理，请检查网络和代理运行状态";
  if (error instanceof SyntaxError) return "回复中断，请刷新对话核对发送结果";
  return error.message;
}

function pageQuery(cursor) {
  return cursor ? "?" + new URLSearchParams({ cursor }) : "";
}

// Bound read-only requests without imposing the same deadline on long turns.
function readDeadline(task, until = Infinity) {
  return setTimeout(() => {
    task.abort(new DOMException("读取超时，请检查网络后重试", "TimeoutError"));
  }, Math.min(60000, until - Date.now()));
}

// Optional list reads must leave time for the rest of login or sync.
// A foreground action cancels both the parent and the optional request.
async function withReadBudget(parent, ms, read) {
  parent.throwIfAborted();
  const task = new AbortController();
  const abort = () => task.abort(parent.reason);
  parent.addEventListener("abort", abort);
  const timer = setTimeout(() => task.abort(), ms);
  try {
    const result = await read(task.signal);
    task.signal.throwIfAborted();
    return result;
  } finally {
    clearTimeout(timer);
    parent.removeEventListener("abort", abort);
  }
}

async function enter(signal, deadline) {
  const [catalog, first] = await Promise.all([
    request("/projects", signal),
    request("/sessions", signal),
  ]);
  signal.throwIfAborted();
  const agent = first.sessions[0]?.agent || catalog.projects[0]?.agent;
  if (current && agent && current.agent !== agent) clear();
  const budget = Math.min(12000, deadline - Date.now() - 1000);
  let page = first;
  if (!current?.projectId) {
    try {
      page = await withReadBudget(signal, budget, optional => restoreSession(first, cursor =>
        request("/sessions?" + new URLSearchParams({ cursor, limit: 100 }), optional), current?.id));
    } catch (error) {
      if (signal.aborted || error.status === 401) throw error;
      // A broken or slow cursor must not block the whole workspace.
      page = { ...first, restoreFailed: true };
    }
  }
  signal.throwIfAborted();
  lastListRead = Date.now();
  configured = catalog.projects;
  sessions = page.sessions;
  listedCount = sessions.length;
  nextList = page.nextCursor;
  alertIn($("listError"), page.restoreFailed ? "暂时无法定位上次会话，请稍后刷新页面或从列表选择。" : "");
  connected = true;
  search.value = "";
  folded.clear();
  // Reauthentication retains the selected workspace and unsent draft.
  const previous = current;
  const selected = previous?.projectId
    ? configured.find(p => p.id === previous.projectId)
    : sessions.find(s => s.id === previous?.id);
  if (previous?.projectId && selected) {
    newSession(selected);
  } else if (previous && !selected) {
    select(previous, !!previous.projectId || !nextList);
  } else {
    select(selected || page.selected || sessions[0], false, !page.restoreFailed);
    if (page.selected) requestAnimationFrame(() => {
      $("projects").querySelector("[aria-current]")?.scrollIntoView({ block: "nearest" });
    });
  }
}

// Keep older rows visible across a passive refresh. Only items before
// listedCount are confirmed in the current pagination order. Moving a
// single chat can otherwise cause an old cursor to skip an entire page.
function applyList(page, cursor, passive = false) {
  const sameStart = passive && page.nextCursor && page.sessions.length <= listedCount &&
    page.sessions.every((s, i) => s.id === sessions[i]?.id);
  const extend = cursor || (sameStart && listedCount > page.sessions.length && nextList);
  const items = new Map((extend ? sessions.slice(0, listedCount) : []).map(s => [s.id, s]));
  for (const s of page.sessions) items.set(s.id, s);
  listedCount = items.size;
  const listed = items.get(current?.id);
  const next = passive && extend ? nextList : page.nextCursor;
  if ((cursor || passive) && next) {
    for (const s of sessions) if (!items.has(s.id)) items.set(s.id, s);
  }
  const entries = [...items.values()];
  const rerender = !passive || JSON.stringify(entries) !== JSON.stringify(sessions) || next !== nextList;
  sessions = entries;
  nextList = next;
  if (!current && sessions.length) {
    select(sessions[0]);
    return;
  }
  if (listed) {
    current = listed;
    missingSession = false;
    if (rerender) renderHeader();
  } else if (current && !current.projectId && !nextList) {
    missingSession = true;
    const draft = drafts.get(current.id);
    if (draft) delete draft.offer;
  }
  if (rerender) renderProjects();
  updateSend();
}

let lastListRead = 0;
async function refreshVisible(signal, immediate) {
  const selected = current;
  const refreshList = async () => {
    const page = await withReadBudget(signal, 8000, child => request("/sessions", child));
    signal.throwIfAborted();
    lastListRead = Date.now();
    applyList(page, null, true);
    signal.throwIfAborted();
  };
  const listDue = immediate || Date.now() - lastListRead >= 24000;
  // Refresh the listing independently of history. A removed thread can
  // return a permanent history error, but must still be marked unavailable.
  let listFailure;
  if (listDue) {
    try {
      await refreshList();
    } catch (error) {
      signal.throwIfAborted();
      listFailure = error;
    }
  }
  if (selected && !selected.projectId && !missingSession && !message.disabled) {
    const changed = await mergeRecent(selected, signal);
    if (changed && !listDue) await refreshList();
  }
  if (listFailure) throw listFailure;
}

async function loadList(cursor) {
  if (!connected || listing || sending) return;
  const task = new AbortController();
  const deadline = readDeadline(task);
  listing = task;
  sync.stop();
  alertIn($("listError"));
  $("moreSessions").disabled = $("reloadList").disabled = true;
  try {
    const page = await request("/sessions" + pageQuery(cursor), task.signal);
    if (task.signal.aborted) return;
    if (!cursor) lastListRead = Date.now();
    applyList(page, cursor);
  } catch (error) {
    if (listing !== task || task.signal.reason?.name === "AbortError") return;
    alertIn($("listError"), failure(task.signal.reason || error));
  } finally {
    clearTimeout(deadline);
    if (listing === task) {
      listing = null;
      updateSend();
    }
  }
}

$("moreSessions").onclick = () => loadList(nextList);
$("reloadList").onclick = () => loadList();

function lock() {
  connected = false;
  sync.stop();
  clearTimeout(queueTimer);
  // An expired login stops background polling for all sessions.
  // Keep unresolved receipts until the user checks the original conversation.
  for (const pending of queued.values()) pending.until = 0;
  for (const draft of drafts.values()) delete draft.offer;
  listing?.abort();
  reading?.abort();
  sending?.abort();
  sending = reading = listing = null;
  $("dialog").close();
  sidebar(!mobile.matches);
  $("moreSessions").disabled = $("reloadList").disabled = false;
  $("older").disabled = $("reload").disabled = false;
  document.body.classList.remove("connected");
}

function clear() {
  lock();
  configured = [];
  sessions = [];
  current = nextList = nextHistory = null;
  drafts.clear();
  queued.clear();
  folded.clear();
  search.value = message.value = "";
  alertIn($("listError"));
  alertIn($("notice"));
  timeline.reset();
  $("choices").replaceChildren();
  $("projects").replaceChildren();
  renderHeader();
  updateSend();
}

function preview() {
  clear();
  sessions = examples;
  select(examples[0]);
}

function newSession(project) {
  if (!connected || sending) return;
  $("dialog").close();
  if (mobile.matches) sidebar(false);
  search.value = "";
  folded.delete(project.cwd);
  select(projectDraft(project));
  message.focus();
}

function chooseProject() {
  if (!connected || sending) return;
  $("dialogTitle").textContent = "选择项目";
  $("details").hidden = $("instructions").hidden = true;
  $("chooseProject").hidden = false;
  const choices = $("choices");
  choices.replaceChildren();
  if (!configured.length) {
    choices.append(el("p", "", "尚未配置可新建会话的项目。请在 projects.json 中列出目录或启动时使用 -project。"));
  }
  for (const project of configured) {
    const button = el("button");
    const label = el("span", "", project.name);
    label.append(el("small", "", project.cwd));
    button.append(icon("folder"), label, icon("right"));
    button.onclick = () => newSession(project);
    choices.append(button);
  }
  $("dialog").showModal();
}

$("quickNew").onclick = $("newSession").onclick = chooseProject;

function welcome() {
  const box = el("div", "welcome");
  box.append(icon("folder"));
  if (current?.projectId && missingSession) {
    box.append(el("h2", "", folder(current)), el("p", "", "此项目无法再新建会话。"));
  } else if (current?.projectId) {
    box.append(el("h2", "", "在 " + folder(current) + " 开始新会话"),
      el("p", "", current.cwd), el("p", "", "发送第一条消息时，将创建独立的 " + agentName(current) + " 会话。"));
  } else if (configured.length) {
    const pick = el("button", "primary", "选择项目");
    pick.onclick = chooseProject;
    box.append(el("h2", "", "开始新会话"), el("p", "", "选择一个项目，发送你的第一条消息。"), pick);
  } else {
    box.append(el("h2", "", "暂无会话"),
      el("p", "", "尚未配置可新建会话的项目。请在 projects.json 中列出目录或启动时使用 -project，或在原应用中创建会话后刷新列表。"));
  }
  log.replaceChildren(box);
}

function renderHeader() {
  message.placeholder = current?.projectId ? "输入第一条消息…" : "输入消息，继续对话…";
  $("title").textContent = current?.title || current?.id || "暂无会话";
  $("workspace").textContent = current ? folder(current) : "";
  $("workspace").title = current?.cwd || "";
  $("agent").textContent = current ? agentName(current) : "";
  const codex = current?.agent === "codex" && !current.projectId;
  // The provider is not a model name. Only display what this thread reports.
  const effort = codex && current.reasoningEffort;
  $("model").hidden = $("effort").hidden = !codex;
  $("model").textContent = codex ? current.model || "模型未知" : "";
  $("effort").textContent = effort ? effort[0].toUpperCase() + effort.slice(1) : codex ? "强度未知" : "";
  $("model").title = codex ? "会话模型 · " + $("model").textContent : "";
  $("effort").title = codex ? "推理强度 · " + $("effort").textContent : "";
  document.querySelector(".crumb").hidden = $("info").hidden = !current;
  if (current && $("dialog").open && !$("details").hidden) renderDetails();
}

function select(session, missing = false, remember = true) {
  if (sending) return alertIn($("notice"), "正在回复，完成后可切换会话");
  clearTimeout(queueTimer);
  sync.stop();
  reading?.abort();
  reading = null;
  current = session;
  if (connected && !missing && remember) rememberSession(session);
  missingSession = missing;
  nextHistory = null;
  alertIn($("notice"));
  timeline.reset();
  $("older").hidden = true;
  renderHeader();
  document.body.classList.toggle("connected", connected);
  $("listTitle").textContent = connected ? "项目会话" : "示例项目";
  $("status").textContent = connected ? "已连接" : "未连接";
  $("example").hidden = $("help").hidden = $("backToLogin").hidden = connected;
  $("newSession").hidden = $("quickNew").hidden = $("reloadList").hidden = $("disconnect").hidden = !connected;
  $("composer").hidden = !connected || !session;
  $("reload").hidden = !connected || !session || !!session.projectId;
  message.value = drafts.get(session?.id)?.text || "";
  message.disabled = !connected || !session;
  updateSend();
  renderProjects();
  if (!session || session.projectId) {
    welcome();
  } else if (!connected) {
    log.append(userMessage(session.question), assistant(session, session.answer).row);
    scroll.scrollTop = 0;
  } else {
    loadHistory();
  }
}

const noReply = "本轮已结束，但没有文字回复。请先核对原会话，重新发送会开启新一轮。";

// A dropped HTTP response can still leave a completed turn in DSH. Only
// clear the matching draft. Never infer delivery from message text alone.
function reconcileDraft(turns) {
  const retry = drafts.get(current.id)?.retry;
  if (!retry) return;
  for (const turn of turns) {
    const index = (turn.items || []).findIndex(it =>
      it.type === "userMessage" && it.requestId === retry.requestId && it.content?.[0]?.text === retry.text
    );
    if (index < 0) continue;
    if (!turn.status || turn.status === "inProgress") return;
    // Match the adapter, which only counts text after this specific prompt.
    const answered = turn.items.slice(index + 1).some(it => it.type === "agentMessage" && it.text);
    if (turn.status === "completed" && answered) alertIn($("notice"));
    if (turn.status === "completed" && answered && message.value === retry.text) {
      message.value = "";
      drafts.delete(current.id);
    } else {
      drafts.set(current.id, { text: message.value });
      if (turn.status === "completed" && !answered) alertIn($("notice"), noReply);
    }
    updateSend();
    return;
  }
}

// Queue submissions are processed by another Codex client. Never attribute
// a reply to this page based on text alone, or retry a missing receipt.
function reconcileQueue(turns) {
  const pending = queued.get(current.id);
  if (!pending) return;
  const match = turns.find(t => t.items?.some(item =>
    item.type === "userMessage" && item.clientId === pending.requestId && item.content?.[0]?.text === pending.text
  ));
  if (!match) return;
  if (pending.uncertain && message.value === pending.text) {
    message.value = "";
    drafts.delete(current.id);
  }
  pending.uncertain = false;
  pending.started = true;
  if (match.status && match.status !== "inProgress" && !missingOutcome(current, match)) queued.delete(current.id);
}

function scheduleQueueCheck() {
  clearTimeout(queueTimer);
  const pending = queued.get(current?.id);
  if (!connected || !pending || document.hidden || reading) return;
  const remaining = pending.until - Date.now();
  if (remaining <= 0) return;
  queueTimer = setTimeout(() => {
    if (Date.now() >= pending.until) updateSend();
    else loadHistory(null, true);
  }, Math.min(3000, remaining));
}

document.addEventListener("visibilitychange", () => {
  if (!connected || !queued.has(current?.id)) return;
  updateSend();
  scheduleQueueCheck();
});

function setHistoryCursor(cursor) {
  nextHistory = cursor;
  $("older").hidden = !cursor;
}

// Reuse a queue check or manual refresh as the first page. Only reconcile
// receipts after the entire gap has been read and rendered successfully.
async function mergeRecent(session, signal, first) {
  const path = "/sessions/" + encodeURIComponent(session.id) + "/history";
  const read = async query => {
    const page = await request(path + query + "&view=messages", signal);
    signal.throwIfAborted();
    if (page.sessionId !== session.id) throw new Error("会话不匹配，请刷新列表");
    return page;
  };
  const update = await timeline.refresh(session, first || await read("?limit=3"), read, setHistoryCursor);
  signal.throwIfAborted();
  if (!update) return false;
  reconcileQueue(update.turns);
  reconcileDraft(update.turns);
  if (!log.childElementCount) log.append(el("p", "", "暂无文字消息"));
  return update.changed;
}

async function loadHistory(cursor, background = false) {
  if (!connected || !current || current.projectId) return;
  clearTimeout(queueTimer);
  const task = new AbortController();
  // A stalled poll must not keep the page locked past the tracking deadline.
  const pending = queued.get(current.id);
  const deadline = readDeadline(task, background ? pending.until : undefined);
  reading = task;
  $("older").disabled = $("reload").disabled = true;
  const initial = !cursor && !background && (!log.childElementCount || message.disabled);
  if (initial) {
    message.disabled = true;
    log.replaceChildren(el("p", "", "正在读取会话…"));
  }
  updateSend();
  if (!background) alertIn($("notice"));
  try {
    const query = background ? "?limit=3" : pageQuery(cursor);
    const page = await request("/sessions/" + encodeURIComponent(current.id) + "/history" + query, task.signal);
    if (task.signal.aborted) return;
    if (page.sessionId !== current.id) throw new Error("会话不匹配，请刷新列表");
    if (background || (!initial && !cursor && (pending || timeline.pending))) {
      await mergeRecent(current, task.signal, page);
      return;
    }
    const height = scroll.scrollHeight;
    if (cursor) {
      log.querySelector(":scope > p")?.remove();
      timeline.prepend(current, page.turns);
    } else {
      timeline.reset(current, page.turns);
    }
    reconcileQueue(page.turns);
    reconcileDraft(page.turns);
    if (!log.childElementCount) log.append(el("p", "", "暂无文字消息"));
    setHistoryCursor(page.nextCursor);
    scroll.scrollTop = cursor ? scroll.scrollTop + scroll.scrollHeight - height : scroll.scrollHeight;
    message.disabled = false;
  } catch (error) {
    if (reading !== task || task.signal.reason?.name === "AbortError") return;
    if (background) return;
    if (initial) log.replaceChildren(el("p", "", "读取失败，请点击右上角刷新"));
    alertIn($("notice"), failure(task.signal.reason || error));
  } finally {
    clearTimeout(deadline);
    if (reading === task) {
      reading = null;
      $("older").disabled = $("reload").disabled = false;
      updateSend();
      scheduleQueueCheck();
    }
  }
}

$("older").onclick = () => loadHistory(nextHistory);
$("reload").onclick = () => loadHistory();

function updateSend() {
  sync.schedule();
  const pending = queued.get(current?.id);
  const offer = !missingSession && drafts.get(current?.id)?.offer;
  const expired = pending && pending.until <= Date.now();
  $("unavailable").hidden = !missingSession;
  if (missingSession) {
    $("unavailable").textContent = current?.projectId
      ? "项目已不在配置列表中，已暂停发送。请复制保存草稿后再切换项目。"
      : "当前会话已不在会话列表中，已暂停发送。草稿仍在，请刷新列表核对。";
  }
  $("newSession").disabled = $("quickNew").disabled = !!sending;
  $("projects").inert = !!sending;
  $("moreSessions").disabled = $("reloadList").disabled = !!sending || !!listing;
  $("send").disabled = !connected || !!sending || missingSession || !!pending || !!reading || message.disabled || !message.value.trim();
  $("queuePanel").hidden = !pending && !offer;
  $("enqueue").hidden = !offer;
  $("enqueue").disabled = !!sending || !!reading || message.disabled;
  $("stopTracking").hidden = !expired;
  $("queuePreview").hidden = !pending;
  if ($("queuePreview").textContent !== (pending?.text || "")) $("queuePreview").textContent = pending?.text || "";
  let status = "";
  if (expired) status = "请在原会话核对结果。停止跟踪不会撤回消息。";
  else if (pending?.uncertain) status = "未确认是否入队。正在核对原会话，请勿重发。";
  else if (pending?.started) status = "原会话已收到消息，正在等待结果…";
  else if (pending) status = "已加入 Codex 队列，原会话处理后会自动更新。";
  else if (offer) status = sending ? "正在加入 Codex 队列…" : "另一端的 Codex 正在使用这条会话。消息尚未发送，可排队等它处理。";
  if ($("queueStatus").textContent !== status) $("queueStatus").textContent = status;
}

$("stopTracking").onclick = () => {
  queued.delete(current.id);
  clearTimeout(queueTimer);
  updateSend();
};

$("enqueue").onclick = async () => {
  const id = current.id;
  const { text, offer: requestId } = drafts.get(id) || {};
  if (sending || reading || missingSession || !connected || !requestId || text !== message.value) return;
  const task = new AbortController();
  sending = task;
  message.disabled = $("older").disabled = $("reload").disabled = true;
  updateSend();
  alertIn($("notice"));
  const pending = { text, requestId, until: Date.now() + 120000 };
  // Leave time to reconcile an uncertain submission against the original thread.
  const receiptTimeout = setTimeout(() => task.abort(), 30000);
  try {
    const response = await request("/sessions/" + encodeURIComponent(id) + "/queue", task.signal, { text, requestId });
    const receipt = await response.json();
    if (task.signal.aborted) return;
    if (response.status !== 202 || receipt.sessionId !== id || receipt.requestId !== requestId || !receipt.queueId) {
      throw new Error("队列回执不匹配");
    }
    drafts.delete(id);
    message.value = "";
    queued.set(id, pending);
  } catch (error) {
    if (sending !== task) return;
    drafts.set(id, { text });
    if (error.status === 409) alertIn($("notice"), "排队确认已失效或已使用，请先在原会话核对。");
    else if (error.status === 501) alertIn($("notice"), "此版本的 Codex 不支持排队，请在原客户端继续。");
    else if (error.status < 500) alertIn($("notice"), failure(error));
    else queued.set(id, { ...pending, uncertain: true });
  } finally {
    clearTimeout(receiptTimeout);
    if (sending === task) {
      sending = null;
      message.disabled = $("older").disabled = $("reload").disabled = false;
      updateSend();
      scheduleQueueCheck();
    }
  }
};

message.oninput = () => {
  drafts.set(current.id, { retry: drafts.get(current.id)?.retry, text: message.value });
  updateSend();
};
message.onkeydown = e => {
  if (e.key === "Enter" && !e.shiftKey && !e.isComposing && e.keyCode !== 229) {
    e.preventDefault();
    if (!$("send").disabled) $("composer").requestSubmit();
  }
};

function newRequestId() {
  // Browsers omit randomUUID on LAN HTTP origins. DSH accepts hex IDs too.
  if (crypto.randomUUID) return crypto.randomUUID();
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  return Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("");
}

$("composer").onsubmit = async e => {
  e.preventDefault();
  const text = message.value;
  if (sending || reading || missingSession || !connected || !current || queued.has(current.id) || message.disabled || !text.trim()) return;
  const data = { text };
  const projectId = current.projectId;
  // A list from before this send may omit the new thread or report
  // older model settings than the ones confirmed by turn.accepted.
  listing?.abort();
  if (!projectId && current.agent === "dsh") {
    const prior = drafts.get(current.id)?.retry;
    data.requestId = prior?.text === text ? prior.requestId : newRequestId();
    drafts.set(current.id, { text, retry: data });
  } else {
    drafts.set(current.id, { text });
  }
  const task = new AbortController();
  sending = task;
  message.value = "";
  message.disabled = $("older").disabled = $("reload").disabled = true;
  updateSend();
  alertIn($("notice"));
  const question = userMessage(text);
  const answer = assistant(current);
  log.querySelector(":scope > p, :scope > .welcome")?.remove();
  log.append(question, answer.row);
  scroll.scrollTop = scroll.scrollHeight;
  // Both adapters allow five minutes per turn. If the network stalls beyond
  // that window, keep the draft and any DSH retry ID until a manual check.
  const deadline = setTimeout(() => {
    task.abort(new DOMException("等待回复超时，请刷新对话核对发送结果", "TimeoutError"));
  }, 330000);
  try {
    const path = projectId
      ? "/projects/" + encodeURIComponent(projectId) + "/sessions"
      : "/sessions/" + encodeURIComponent(current.id) + "/messages";
    const response = await request(path, task.signal, data);
    if (sending !== task) return;
    const result = await readReply(response, current, text => {
      const pinned = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 80;
      answer.content.textContent = text;
      answer.content.classList.remove("thinking");
      if (pinned) scroll.scrollTop = scroll.scrollHeight;
    }, event => {
      if (sending !== task || !current.projectId || !event.sessionId || event.cwd !== current.cwd ||
          sessions.some(s => s.id === event.sessionId)) {
        throw new Error("新会话信息不匹配，请刷新列表核对。");
      }
      // From this point any retry belongs to the newly created native ID.
      const draft = drafts.get(current.id);
      drafts.delete(current.id);
      current = {
        id: event.sessionId, title: text.trim().split("\n")[0].slice(0, 80),
        cwd: event.cwd, agent: current.agent, updatedAt: Math.floor(Date.now() / 1000),
        model: event.model, reasoningEffort: event.reasoningEffort,
      };
      if (current.agent === "dsh" && event.requestId) {
        data.requestId = event.requestId;
        draft.retry = data;
      }
      drafts.set(current.id, draft);
      sessions.unshift(current);
      listedCount++;
      rememberSession(current);
      $("reload").hidden = false;
      renderHeader();
      renderProjects();
      return current;
    }, event => {
      if (sending !== task || current.agent !== "codex" || !event.model) return;
      current.model = event.model;
      current.reasoningEffort = event.reasoningEffort;
      renderHeader();
    });
    if (sending !== task) return;
    const pinned = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 80;
    answer.finish(result.text);
    timeline.submitted(result.turnId, [question, answer.row]);
    if (pinned) scroll.scrollTop = scroll.scrollHeight;
    drafts.delete(current.id);
    alertIn($("notice"));
  } catch (error) {
    if (sending !== task) return;
    if (data.requestId && data.requestId === error.finishedRequest) drafts.set(current.id, { text });
    message.value = text;
    question.remove();
    answer.row.remove();
    if (current.projectId) {
      welcome();
      const reason = error.status && error.status < 500
        ? failure(error)
        : "未能确认新会话是否已创建，请先刷新会话列表核对，避免重复创建。";
      alertIn($("notice"), reason);
    } else if (!projectId && current.agent === "codex" && error.offer) {
      drafts.set(current.id, { text, offer: error.offer });
    } else {
      alertIn($("notice"), failure(task.signal.reason || error));
    }
  } finally {
    clearTimeout(deadline);
    if (sending === task) {
      sending = null;
      message.disabled = $("older").disabled = $("reload").disabled = false;
      updateSend();
      if (projectId) renderProjects();
      if (!mobile.matches) message.focus();
    }
  }
};

const login = setupLogin({ enter, lock, clear, preview });
