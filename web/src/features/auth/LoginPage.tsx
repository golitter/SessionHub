import { useLayoutEffect, useRef, useState } from "react"
import { ArrowRight, ChevronRight, Eye, EyeOff, KeyRound, Monitor } from "lucide-react"
import { useNavigate } from "react-router"
import { useStore } from "zustand"
import { Button, IconButton } from "@/components/ui/button"
import { lan, logo, useWorkspace } from "@/app/context"
import { Guide } from "./Guide"
import { credentials } from "./login"

export function LoginPage() {
  const { login } = useWorkspace()
  const { status, error, retry, connected, unified, mailLogin = "enabled" } = useStore(login.store)
  const credential = credentials[mailLogin]
  const field = useRef<HTMLInputElement>(null)
  const [reveal, setReveal] = useState(false)
  const [guide, setGuide] = useState(false)
  const navigate = useNavigate()
  useLayoutEffect(() => {
    const input = field.current!
    if (error && !retry) input.focus()
    if (connected || status) input.value = ""
  }, [connected, status, error, retry])

  return (
    <section
      id="loginPage"
      className="flex min-w-0 flex-1 overflow-auto"
      aria-labelledby="loginTitle"
      hidden={connected}
    >
      <div className="login-card m-auto flex flex-col items-center">
        <img src={logo} width="56" height="56" alt="" />
        <h1 id="loginTitle">登录 SessionHub</h1>
        <div className="address">
          <Monitor />
          <span id="loginAddress">{location.host}</span>
        </div>
        {status && (
          <p id="loginStatus" role="status">
            {status}
          </p>
        )}
        {error && (
          <div id="loginNotice" role="alert">
            {error}
          </div>
        )}
        <form
          id="connect"
          method="post"
          autoComplete="off"
          hidden={!!status || !!retry}
          onSubmit={(e) => {
            e.preventDefault()
            const input = field.current!
            const key = input.value.trim()
            input.value = ""
            setReveal(false)
            void login.connect("login", key)
          }}
        >
          <div className="login-label">
            <label htmlFor="token">{credential.label}</label>
            <Button variant="ghost" id="guide" onClick={() => setGuide(true)}>
              查看指引
            </Button>
          </div>
          <div className="credential">
            <KeyRound />
            <input
              ref={field}
              id="token"
              aria-label={unified && mailLogin !== "disabled" ? undefined : "访问令牌"}
              type={reveal ? "text" : "password"}
              placeholder={credential.placeholder}
              aria-describedby="hint loginNotice"
              autoCapitalize="none"
              spellCheck={false}
              autoComplete="off"
              required
            />
            <IconButton label={reveal ? "隐藏令牌" : "显示令牌"} onClick={() => setReveal(!reveal)}>
              {reveal ? <EyeOff /> : <Eye />}
            </IconButton>
          </div>
          <p id="hint">
            {lan && <span id="tokenHelp">HTTP 未加密，请仅在可信局域网登录。</span>}
            {credential.hint}
          </p>
          <Button type="submit" id="login">
            {unified ? "连接统一后端" : lan ? "连接代理" : "连接本机"}
            <ArrowRight />
          </Button>
        </form>
        {retry && (
          <div id="retryPanel">
            <Button onClick={() => login.connect(retry)}>
              {retry === "logout" ? "重试退出" : "重试加载"}
            </Button>
            {retry !== "logout" && (
              <Button id="cancelLogin" variant="plain" onClick={() => login.connect("logout")}>
                退出登录
              </Button>
            )}
          </div>
        )}
        {!status && (!retry || retry === "restore") && (
          <Button id="preview" variant="plain" onClick={() => navigate("/examples")}>
            浏览示例
            <ChevronRight />
          </Button>
        )}
      </div>
      {guide && <Guide unified={unified} mailLogin={mailLogin} close={() => setGuide(false)} />}
    </section>
  )
}
