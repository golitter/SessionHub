export function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text != null) node.textContent = text;
  return node;
}

export function icon(name) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  const use = document.createElementNS(ns, "use");
  svg.setAttribute("aria-hidden", "true");
  use.setAttribute("href", "#i-" + name);
  svg.append(use);
  return svg;
}

// Plain HTTP on the LAN may lack the Clipboard API. Keep the fallback
// synchronous with the click and never copy the surrounding conversation.
function copySelection(text) {
  const focus = document.activeElement;
  const field = el("textarea", "copy-source");
  field.readOnly = true;
  field.value = text;
  document.body.append(field);
  try {
    field.focus({ preventScroll: true });
    field.select();
    return document.execCommand("copy");
  } finally {
    field.remove();
    focus?.focus({ preventScroll: true });
  }
}

let toastTimer;
function copyButton(text, code = false) {
  const button = el("button", code ? "" : "icon copy");
  button.title = code ? "复制代码" : "复制回复";
  button.setAttribute("aria-label", button.title);
  button.append(icon("copy"), code ? "复制" : "");
  button.onclick = async () => {
    const toast = document.getElementById("toast");
    try {
      if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(text);
      else if (!copySelection(text)) throw new Error("copy unavailable");
      toast.textContent = "已复制";
    } catch {
      toast.textContent = "请选中文字后手动复制";
    }
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { toast.textContent = ""; }, 1700);
  };
  return button;
}

function snippet(language, source) {
  const box = el("div", "snippet");
  const head = el("div");
  const names = { typescript: "TypeScript", javascript: "JavaScript", css: "CSS", go: "Go" };
  head.append(icon("code"), Object.hasOwn(names, language) ? names[language] : language || "代码", copyButton(source, true));
  const pre = el("pre");
  const tokens = /("[^"\n]*"|'[^'\n]*')|\b(const|let|var|async|function|await|return|if|else|new|func|def|import|from)\b|\b\w+(?=\()/g;
  let start = 0;
  for (const match of source.matchAll(tokens)) {
    const kind = match[1] ? "string" : match[2] ? "keyword" : "call";
    pre.append(source.slice(start, match.index), el("span", kind, match[0]));
    start = match.index + match[0].length;
  }
  pre.append(source.slice(start));
  box.append(head, pre);
  return box;
}

// Only render code fences, inline code and bold. All transcript content
// remains text, including HTML, command output and file paths.
function format(node, text) {
  node.replaceChildren();
  let start = 0;
  for (const match of text.matchAll(/^```([\w.+#-]*)[ \t]*\r?\n([\s\S]*?)\r?\n```[ \t]*\r?$|`([^`\n]+)`|\*\*([^*\n]+)\*\*/gm)) {
    const [raw, language, source, code, bold] = match;
    let leading = text.slice(start, match.index);
    start = match.index + raw.length;
    if (source != null) {
      node.append(leading.trimEnd(), snippet(language, source));
      while (/[\r\n]/.test(text[start] || "")) start++;
    } else {
      node.append(leading, code ? el("code", null, code) : el("strong", null, bold));
    }
  }
  node.append(text.slice(start));
}

export function agentName(session) {
  return session.agent === "dsh" ? "DSH" : "Codex";
}

export function userMessage(text) {
  const row = el("div", "message user");
  const avatar = el("span", "avatar");
  avatar.append(icon("user"));
  row.append(avatar, el("div", "content", text));
  return row;
}

export function assistant(session, text) {
  const row = el("div", "message " + session.agent);
  const avatar = el("span", "avatar");
  avatar.append(icon(session.agent === "dsh" ? "code" : "terminal"));
  const body = el("div", "answer");
  const name = el("div", "speaker", agentName(session));
  if (session.time) name.append(el("small", null, session.time));
  const content = el("div", "content");
  body.append(name, content);
  row.append(avatar, body);
  function finish(answer) {
    content.className = "content";
    format(content, answer || "本轮没有文字回复");
    if (answer) body.append(copyButton(answer));
  }
  if (text != null) finish(text);
  else {
    content.classList.add("thinking");
    content.textContent = "正在回复…";
  }
  return { row, content, finish };
}

// A separate App Server can report a still-running turn as interrupted
// until the writer persists the terminal event.
export function missingOutcome(session, turn) {
  return session.agent === "codex" && turn.status === "interrupted" && turn.completedAt == null && !turn.error;
}

export function historyRows(session, turns) {
  const rows = document.createDocumentFragment();
  for (const turn of turns.slice().reverse()) {
    for (const item of turn.items ?? []) {
      if (item.type === "userMessage") {
        const text = item.content?.filter(b => b.type === "text").map(b => b.text).join("\n");
        rows.append(userMessage(text || "非文本消息"));
      } else if (item.type === "agentMessage" && item.text) {
        rows.append(assistant(session, item.text).row);
      }
    }
    if (missingOutcome(session, turn)) {
      rows.append(el("div", "thinking", "尚未收到本轮的结束记录"));
    } else if (turn.status && turn.status !== "completed") {
      const status = turn.status === "inProgress" ? "本轮尚未结束" : "本轮未完成";
      rows.append(el("div", "failed", [status, turn.errorCode || turn.error?.message].filter(Boolean).join(" · ")));
    }
  }
  return rows;
}

// Network chunks can split a JSON line or a UTF-8 character. A completed
// Codex item replaces its deltas. DSH emits only completed items.
export async function readReply(response, session, update, onCreated, onAccepted) {
  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
  let buffer = "", partial = "", final = "", terminal;
  for (;;) {
    let chunk;
    try {
      chunk = await reader.read();
    } catch (error) {
      // A complete terminal line is authoritative even if the connection
      // drops while waiting for EOF. Restoring the draft would invite a duplicate.
      if (terminal) break;
      throw error;
    }
    const { value, done } = chunk;
    buffer += value || "";
    const lines = buffer.split("\n");
    buffer = done ? "" : lines.pop();
    for (const line of lines) {
      if (!line.trim() || terminal) continue;
      const event = JSON.parse(line);
      if (session.projectId) {
        if (event.type !== "session.created") throw new Error("未收到新会话 ID，请刷新列表核对。");
        session = onCreated(event);
        continue;
      }
      if (event.type === "session.created") throw new Error("收到重复的新会话 ID，请刷新列表核对。");
      const params = event.params || {};
      if ((event.sessionId && event.sessionId !== session.id) || (params.threadId && params.threadId !== session.id)) {
        throw new Error("收到其他会话的回复，已停止读取");
      }
      if (event.type === "turn.accepted") onAccepted(event);
      // Drain the body after the terminal event so the request can finish.
      if (event.type === "turn.error" || event.method === "turn/completed") terminal = event;
      if (event.method === "item/agentMessage/delta") {
        partial += params.delta;
        update(final + partial);
      }
      if (event.method === "item/completed" && params.item?.type === "agentMessage") {
        final += (params.item.text || partial) + "\n\n";
        partial = "";
        update(final.trimEnd());
      }
    }
    if (done) break;
  }
  if (!terminal) throw new Error("回复中断，请刷新对话核对发送结果");
  if (terminal.type === "turn.error") {
    if (terminal.message?.includes("input-required")) throw new Error("请先在 DSH 中完成回答或审批");
    const failure = new Error(terminal.message || terminal.errorCode || "本轮回复失败");
    // DSH attaches a turn ID only after it confirms a terminal failure.
    // A transport error has no turn ID and should retain the retry ID.
    if (session.agent === "dsh" && terminal.turnId) failure.finishedRequest = terminal.requestId;
    throw failure;
  }
  const turn = terminal.params?.turn;
  if (turn?.status !== "completed") throw new Error(turn?.error?.message || "本轮未完成，请刷新对话确认");
  return { text: (final + partial).trimEnd(), turnId: turn.id || terminal.turnId };
}
