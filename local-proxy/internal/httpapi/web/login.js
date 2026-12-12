import { icon } from "./messages.js";
import { forgetSessions } from "./position.js";

const $ = id => document.getElementById(id);
const lan = location.protocol === "http:" && !window.isSecureContext;
const endpoint = "/api/v1/browser-session";
export const webHeaders = { "X-SessionHub": "web" };

export function setupLogin({ enter, lock, clear, preview }) {
  const input = $("token");
  const form = $("connect");
  const tabs = typeof BroadcastChannel === "function" && new BroadcastChannel("sessionhub-login");
  let active;

  $("loginAddress").textContent = location.host;
  if (lan) {
    $("proxy").textContent = "局域网代理";
    $("proxy").title = location.host;
    $("login").querySelector("span").textContent = "连接代理";
    $("tokenHelp").hidden = $("lanGuide").hidden = false;
    $("localGuide").hidden = true;
  }

  function conceal() {
    input.type = "password";
    input.value = "";
    $("reveal").replaceChildren(icon("eye"));
    $("reveal").title = "显示令牌";
    $("reveal").setAttribute("aria-label", "显示令牌");
  }

  $("reveal").onclick = () => {
    const reveal = input.type === "password";
    input.type = reveal ? "text" : "password";
    const label = reveal ? "隐藏令牌" : "显示令牌";
    $("reveal").replaceChildren(icon(reveal ? "hide" : "eye"));
    $("reveal").title = label;
    $("reveal").setAttribute("aria-label", label);
  };

  function show({ status, error, retry } = {}) {
    document.body.classList.add("locked");
    $("loginStatus").textContent = status || "";
    $("loginStatus").hidden = !status;
    $("loginNotice").textContent = error || "";
    $("loginNotice").hidden = !error;
    form.hidden = $("preview").hidden = !!status || !!retry;
    $("retryPanel").hidden = !retry;
    if (retry) {
      $("retryLogin").textContent = retry === "logout" ? "重试退出" : "重试加载";
      $("retryLogin").onclick = () => connect(retry);
      $("cancelLogin").hidden = retry === "logout";
    } else if (error) {
      input.focus();
    }
  }

  function expired() {
    lock();
    conceal();
    show({ error: "登录已失效，请重新登录。当前页面的草稿已保留。" });
  }

  // A successful POST sets a persistent HttpOnly cookie. Retrying a list
  // read must never consume the email code again.
  async function connect(mode, key) {
    if (active) return;
    const task = new AbortController();
    active = task;
    const deadline = Date.now() + 60000;
    const timer = setTimeout(() => task.abort(), 60000);
    let retry = mode === "logout" ? "logout" : "restore";
    show({ status: mode === "logout" ? "正在退出…" : "正在连接代理…" });
    try {
      if (mode !== "load") {
        const headers = { ...webHeaders };
        if (key) headers.Authorization = "Bearer " + key;
        const response = await fetch(endpoint, {
          method: mode === "logout" ? "DELETE" : key ? "POST" : "GET",
          headers, signal: task.signal,
        });
        if (active !== task) return;
        if (mode === "logout") {
          if (!response.ok) throw new Error("未能确认退出，请重试。");
          if (tabs) tabs.postMessage("logout");
          return show();
        }
        if (response.status === 204) return show();
        if (response.status === 401) {
          return show({ error: key?.startsWith("SHM-")
            ? "邮件登录码无效、已使用或已过期，请使用本次启动的终端令牌"
            : "访问令牌无效，请核对启动代理的终端" });
        }
        if (!response.ok) throw new Error("无法确认登录，请检查代理状态。");
        conceal();
      }
      retry = "load";
      await enter(task.signal, deadline);
      if (active === task) document.body.classList.remove("locked");
    } catch (error) {
      if (active !== task) return;
      if (error.status === 401) {
        show({ error: "未能恢复登录，请允许此站点使用 Cookie 后重新登录。" });
      } else {
        const reason = task.signal.aborted ? "读取超时，请检查网络后重试" :
          error instanceof TypeError ? "无法连接代理，请检查网络和代理运行状态" : error.message;
        show({ error: reason, retry });
      }
    } finally {
      clearTimeout(timer);
      task.abort();
      if (active === task) active = null;
    }
  }

  form.onsubmit = event => {
    event.preventDefault();
    const key = input.value.trim();
    if (!key) return show({ error: "请输入访问令牌或邮件登录码" });
    // The original credential is needed only for this one exchange.
    conceal();
    connect("login", key);
  };
  $("preview").onclick = () => {
    conceal();
    preview();
    document.body.classList.remove("locked");
  };
  $("backToLogin").onclick = () => {
    clear();
    connect("restore");
  };
  $("disconnect").onclick = $("cancelLogin").onclick = () => {
    forgetSessions();
    clear();
    connect("logout");
  };
  if (tabs) tabs.onmessage = event => {
    if (event.data === "logout") {
      active?.abort();
      active = null;
      forgetSessions();
      clear();
      conceal();
      show();
    }
  };
  connect("restore");
  return { expired };
}
