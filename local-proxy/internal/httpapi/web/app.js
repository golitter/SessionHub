import { examples } from "./examples.js";
import { el, icon, agentName, historyRows, missingOutcome, userMessage, assistant, readReply } from "./messages.js";

const $ = id => document.getElementById(id);
const lan = location.protocol === "http:" && !window.isSecureContext;
const loginLabel = lan ? "连接代理" : "连接本机";
const mobile = matchMedia("(max-width: 800px)");
const search = $("search"), log = $("log"), scroll = $("scroll"), message = $("message");
const folded = new Set(), drafts = new Map(), queued = new Map();
let token = "", sessions = examples, current, nextList, nextHistory;
let listing, reading, sending, queueTimer, pendingLogin, mailSession = false;
let missingSession = false;

if (lan) {
  $("proxy").textContent = "局域网代理";
  $("proxy").title = location.host;
  $("token").placeholder = "访问令牌或邮件登录码…";
  $("login").querySelector("span").textContent = loginLabel;
  $("tokenHelp").textContent = "HTTP 未加密，仅在可信局域网中输入令牌";
  $("localGuide").hidden = true;
  $("lanGuide").hidden = false;
}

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

function renderProjects(focusGroup) {
  const query = search.value.trim().toLowerCase();
  const groups = new Map();
  for (const s of sessions) {
    if (![s.title, s.cwd, s.id, s.agent].some(value => value?.toLowerCase().includes(query))) continue;
    if (!groups.has(s.cwd)) groups.set(s.cwd, []);
    groups.get(s.cwd).push(s);
  }
  const projects = document.createDocumentFragment();
  let restoreFocus;
  for (const [cwd, entries] of groups) {
    const section = el("section");
    const heading = el("button", "project");
    heading.append(icon("folder"), el("span", "", folder(entries[0])), icon("down"));
    heading.title = cwd;
    if (focusGroup === cwd) restoreFocus = heading;
    heading.setAttribute("aria-expanded", !folded.has(cwd));
    heading.onclick = () => {
      if (folded.has(cwd)) folded.delete(cwd);
      else folded.add(cwd);
      renderProjects(cwd);
    };
    section.append(heading);
    if (!folded.has(cwd)) {
      for (const s of entries) {
        const row = el("button", "row");
        row.append(icon("chat"), el("span", "", s.title || s.id), el("small", "", updated(s)));
        row.title = [s.title, agentName(s), s.cwd].join(" · ");
        if (s.id === current?.id) row.setAttribute("aria-current", "true");
        row.onclick = () => {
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
  if ($("dialog").open) return;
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
  $("details").hidden = true;
  $("instructions").hidden = false;
  $("dialog").showModal();
};
$("info").onclick = () => {
  const dl = $("details").querySelector("dl");
  dl.replaceChildren();
  for (const [label, value] of [
    ["会话", current.title], ["助手", agentName(current)], ["工作目录", current.cwd],
    ["创建目录", current.originalCwd], ["会话 ID", token && current.id],
    ["最近更新", current.updatedAt && new Date(current.updatedAt * 1000).toLocaleString("zh-CN")],
  ]) {
    if (value) dl.append(el("dt", "", label), el("dd", "", value));
  }
  $("dialogTitle").textContent = token ? "会话详情" : "示例会话详情";
  $("details").hidden = false;
  $("instructions").hidden = true;
  $("dialog").showModal();
};
$("close").onclick = () => $("dialog").close();
$("dialog").onclose = () => $("details").querySelector("dl").replaceChildren();

async function request(path, signal, body, key = token) {
  const headers = { Authorization: "Bearer " + key };
  if (body) headers["Content-Type"] = "application/json";
  const response = await fetch("/api/v1/sessions" + path, {
    method: body ? "POST" : "GET", headers, signal,
    body: body && JSON.stringify(body),
  });
  if (!response.ok) {
    const result = await response.json().catch(() => ({}));
    let reason = result.error || "请求失败，请稍后重试";
    if (response.status === 401) reason = token
      ? "访问令牌已失效，请保存草稿后断开并重新连接"
      : "令牌无效，请核对启动代理的终端";
    if (response.status === 409) reason = "会话被占用。请等当前回复结束，或关闭占用它的应用后重试";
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

async function exchangeLogin(code, signal) {
  // The exchange can succeed even if fetching the first session page fails.
  if (pendingLogin?.code === code) return pendingLogin.key;
  const response = await fetch("/api/v1/mail-login", {
    method: "POST", headers: { Authorization: "Bearer " + code }, signal,
  });
  if (response.status === 401) throw new Error("邮件登录码无效、已使用或已过期，请使用本次启动的终端令牌");
  if (!response.ok) throw new Error("无法兑换登录码，请核对代理状态");
  const { token: key } = await response.json();
  if (!key || typeof key !== "string") throw new Error("登录响应不完整");
  pendingLogin = { code, key };
  return key;
}

async function loadList(cursor, key = token) {
  const task = new AbortController();
  const deadline = readDeadline(task);
  listing = task;
  const first = !token;
  const errorNode = first ? $("notice") : $("listError");
  alertIn(errorNode);
  $("login").disabled = $("moreSessions").disabled = $("reloadList").disabled = true;
  if (first) {
    $("token").readOnly = true;
    $("login").querySelector("span").textContent = "连接中…";
  }
  try {
    if (first && /^SHM-[A-Za-z0-9_-]{24}$/.test(key)) key = await exchangeLogin(key, task.signal);
    const page = await request(pageQuery(cursor), task.signal, null, key);
    if (task.signal.aborted) return;
    token = key;
    if (first) mailSession = pendingLogin?.key === key;
    pendingLogin = null;
    const items = new Map((cursor ? sessions : []).map(s => [s.id, s]));
    for (const s of page.sessions) items.set(s.id, s);
    sessions = [...items.values()];
    nextList = page.nextCursor;
    if (first) {
      $("token").value = "";
      if ($("token").type === "text") $("reveal").click();
      search.value = "";
      folded.clear();
      select(sessions[0]);
    } else if (!current && sessions.length) {
      select(sessions[0]);
    } else {
      // A live session may have changed directory or acquired a title.
      // Keep its open transcript and unsent draft while updating the header.
      if (current && items.has(current.id)) {
        current = items.get(current.id);
        missingSession = false;
        renderHeader();
      } else if (current && !nextList) {
        // Only a complete list can distinguish a removed session from a
        // selection that moved to a later page. Keep the user's draft.
        missingSession = true;
        const draft = drafts.get(current.id);
        if (draft) delete draft.offer;
      }
      renderProjects();
      updateSend();
    }
  } catch (error) {
    if (listing !== task || task.signal.reason?.name === "AbortError") return;
    if (error.status === 401) pendingLogin = null;
    alertIn(errorNode, failure(task.signal.reason || error));
    if (first) $("token").focus();
  } finally {
    clearTimeout(deadline);
    if (listing === task) {
      listing = null;
      $("token").readOnly = false;
      $("login").disabled = $("moreSessions").disabled = $("reloadList").disabled = false;
      $("login").querySelector("span").textContent = loginLabel;
    }
  }
}

$("token").oninput = () => {
  if ($("token").value.trim() !== pendingLogin?.code) pendingLogin = null;
};
$("reveal").onclick = () => {
  const reveal = $("token").type === "password";
  $("token").type = reveal ? "text" : "password";
  action($("reveal"), reveal ? "hide" : "eye", reveal ? "隐藏令牌" : "显示令牌");
};
$("connect").onsubmit = e => {
  e.preventDefault();
  const key = $("token").value.trim();
  if (!key) return alertIn($("notice"), "请输入访问令牌");
  if (!listing) loadList(null, key);
};
$("moreSessions").onclick = () => loadList(nextList);
$("reloadList").onclick = () => loadList();
$("disconnect").onclick = () => {
  listing?.abort();
  sending?.abort();
  sending = null;
  if (mailSession) {
    // Clear the page immediately. A disconnected device may not reach the
    // proxy, in which case the short server-side lifetime still applies.
    fetch("/api/v1/mail-login", {
      method: "DELETE", headers: { Authorization: "Bearer " + token }, keepalive: true,
    }).catch(() => {});
    mailSession = false;
  }
  token = "";
  sessions = examples;
  nextList = null;
  drafts.clear();
  queued.clear();
  folded.clear();
  search.value = "";
  alertIn($("listError"));
  select(examples[0]);
  sidebar(!mobile.matches);
};

function renderHeader() {
  $("title").textContent = current?.title || current?.id || "暂无会话";
  $("workspace").textContent = current ? folder(current) : "";
  $("workspace").title = current?.cwd || "";
  $("agent").textContent = current ? agentName(current) : "";
  document.querySelector(".crumb").hidden = $("info").hidden = !current;
}

function select(session) {
  if (sending) return alertIn($("notice"), "正在回复，完成后可切换会话");
  clearTimeout(queueTimer);
  reading?.abort();
  reading = null;
  current = session;
  missingSession = false;
  nextHistory = null;
  alertIn($("notice"));
  log.replaceChildren();
  $("older").hidden = true;
  renderHeader();
  document.body.classList.toggle("connected", !!token);
  $("listTitle").textContent = token ? "项目会话" : "示例项目";
  $("status").textContent = token ? "已连接" : "未连接";
  $("example").hidden = $("help").hidden = $("connect").hidden = $("hint").hidden = !!token;
  $("reloadList").hidden = $("disconnect").hidden = !token;
  $("composer").hidden = $("reload").hidden = !token || !session;
  message.value = drafts.get(session?.id)?.text || "";
  updateSend();
  renderProjects();
  if (!session) {
    log.append(el("p", "", "请先在原应用中创建会话，然后刷新会话列表。"));
  } else if (!token) {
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
    if (turn.status === "completed" && answered && message.value === retry.text) {
      message.value = "";
      drafts.delete(current.id);
    } else {
      drafts.set(current.id, { text: message.value });
      if (turn.status === "completed" && !answered) alertIn($("notice"), noReply);
    }
    return;
  }
}

// Queue submissions are processed by another Codex client. Never attribute
// a reply to this page based on text alone, or retry a missing receipt.
function reconcileQueue(turns) {
  const pending = queued.get(current.id);
  if (!pending) return false;
  const match = turns.find(t => t.items?.some(item =>
    item.type === "userMessage" && item.clientId === pending.requestId && item.content?.[0]?.text === pending.text
  ));
  if (!match) return false;
  if (pending.uncertain && message.value === pending.text) {
    message.value = "";
    drafts.delete(current.id);
  }
  pending.uncertain = false;
  pending.started = true;
  if (!match.status || match.status === "inProgress" || missingOutcome(current, match)) return false;
  queued.delete(current.id);
  return true;
}

function scheduleQueueCheck() {
  clearTimeout(queueTimer);
  const pending = queued.get(current?.id);
  if (!pending || document.hidden || reading) return;
  const remaining = pending.until - Date.now();
  if (remaining <= 0) return;
  queueTimer = setTimeout(() => {
    if (Date.now() >= pending.until) updateSend();
    else loadHistory(null, true);
  }, Math.min(3000, remaining));
}

document.addEventListener("visibilitychange", () => {
  if (!queued.has(current?.id)) return;
  updateSend();
  scheduleQueueCheck();
});

async function loadHistory(cursor, background = false) {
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
    // Only read a few recent turns while waiting, then load the normal page
    // once the matching reply is present.
    const query = background ? "?limit=3" : pageQuery(cursor);
    const page = await request("/" + encodeURIComponent(current.id) + "/history" + query, task.signal);
    if (task.signal.aborted) return;
    if (page.sessionId !== current.id) throw new Error("会话不匹配，请刷新列表");
    const delivered = reconcileQueue(page.turns);
    if (background) {
      if (delivered) return loadHistory();
      return;
    }
    const height = scroll.scrollHeight;
    if (!cursor || log.querySelector(":scope > p")) log.replaceChildren();
    log.prepend(historyRows(current, page.turns));
    reconcileDraft(page.turns);
    if (!log.childElementCount) log.append(el("p", "", "暂无文字消息"));
    nextHistory = page.nextCursor;
    $("older").hidden = !nextHistory;
    scroll.scrollTop = cursor ? scroll.scrollTop + scroll.scrollHeight - height : scroll.scrollHeight;
    message.disabled = false;
  } catch (error) {
    if (reading !== task || task.signal.reason?.name === "AbortError") return;
    if (pending && error.status === 401) pending.until = 0;
    else if (background) return;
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
  const pending = queued.get(current?.id);
  const offer = !missingSession && drafts.get(current?.id)?.offer;
  const expired = pending && pending.until <= Date.now();
  $("unavailable").hidden = !missingSession;
  $("send").disabled = missingSession || !!pending || !!reading || message.disabled || !message.value.trim();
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
  if (sending || reading || missingSession || !token || !requestId || text !== message.value) return;
  const task = new AbortController();
  sending = task;
  message.disabled = $("older").disabled = $("reload").disabled = true;
  updateSend();
  alertIn($("notice"));
  const pending = { text, requestId, until: Date.now() + 120000 };
  // Leave time to reconcile an uncertain submission against the original thread.
  const receiptTimeout = setTimeout(() => task.abort(), 30000);
  try {
    const response = await request("/" + encodeURIComponent(id) + "/queue", task.signal, { text, requestId });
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
  if (sending || reading || missingSession || !token || !current || queued.has(current.id) || message.disabled || !text.trim()) return;
  const data = { text };
  if (current.agent === "dsh") {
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
  log.querySelector(":scope > p")?.remove();
  log.append(question, answer.row);
  scroll.scrollTop = scroll.scrollHeight;
  // Both adapters allow five minutes per turn. If the network stalls beyond
  // that window, keep the draft and any DSH retry ID until a manual check.
  const deadline = setTimeout(() => {
    task.abort(new DOMException("等待回复超时，请刷新对话核对发送结果", "TimeoutError"));
  }, 330000);
  try {
    const response = await request("/" + encodeURIComponent(current.id) + "/messages", task.signal, data);
    const result = await readReply(response, current, text => {
      const pinned = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 80;
      answer.content.textContent = text;
      answer.content.classList.remove("thinking");
      if (pinned) scroll.scrollTop = scroll.scrollHeight;
    });
    if (sending !== task) return;
    const pinned = scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight < 80;
    answer.finish(result);
    if (pinned) scroll.scrollTop = scroll.scrollHeight;
    drafts.delete(current.id);
    alertIn($("notice"));
  } catch (error) {
    if (sending !== task) return;
    if (data.requestId && data.requestId === error.finishedRequest) drafts.set(current.id, { text });
    message.value = text;
    question.remove();
    answer.row.remove();
    if (current.agent === "codex" && error.offer) {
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
      if (!mobile.matches) message.focus();
    }
  }
};

select(examples[0]);
