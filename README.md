# SessionHub

Manage conversations across AI assistants and coding agents.

**项目处于原型阶段。** Go 本机代理通过命令行和本地 HTTP 接口读取、续聊 Codex 会话，源码位于 [`local-proxy/`](local-proxy/)。首版计划接入 Codex 和 Claude Code。后续考虑 Doubao CLI 和 CodeBuddy Code。详见[功能规划](docs/TODOs.md)。

## 试用本地 Codex 原型

从源码运行需要 Go 1.22 或以上版本。让 `codex` 在 `PATH` 上可用，续聊会沿用本机 Codex 的账号和配置。在 SessionHub 仓库根目录运行以下命令，将 `SESSION_ID` 换成列表中的 ID。

```sh
go run ./local-proxy/cmd/sessionhub list
go run ./local-proxy/cmd/sessionhub history SESSION_ID
go run ./local-proxy/cmd/sessionhub send SESSION_ID "继续分析昨天的问题"
```

`list` 显示未归档的会话，使用 `-cwd` 可按工作目录筛选。`list` 和 `history` 都返回 `nextCursor`，用 `-cursor` 翻到下一页。`send` 按原会话 ID 续聊，逐行返回 JSON 事件，最终状态见 `turn/completed`。需要交互确认时，本地代理直接向 Codex 返回拒绝或错误。在 Windows 上可通过 `-codex` 指定原生 `codex.exe` 路径，命令选项放在会话 ID 前面。

### 启动本地 HTTP 接口

在 SessionHub 仓库根目录运行 `go run ./local-proxy/cmd/sessionhub serve`。代理默认监听 `127.0.0.1:3210` 并在终端显示本次启动的令牌。需要固定令牌时，可在启动前设置 `SESSIONHUB_TOKEN`。

| 方法 | 路径 | 输入与输出 |
| --- | --- | --- |
| `GET` | `/api/v1/sessions` | 可传 `cwd`、`limit`、`cursor`。返回会话列表和下一页游标。 |
| `GET` | `/api/v1/sessions/{id}/history` | 可传 `limit`、`cursor`。返回原会话的历史和下一页游标。 |
| `POST` | `/api/v1/sessions/{id}/messages` | 请求正文为 `{"text":"继续分析昨天的问题"}`。回复逐行返回 JSON 事件。 |

各接口接收 `Authorization: Bearer TOKEN`。发送消息时使用 `Content-Type: application/json`。`turn.accepted` 表示已开始执行，`turn/completed` 的状态表示最终结果。开始回复后，若代理在收到 `turn/completed` 前遇到上游错误，会发送 `turn.error`。JSON 响应与每条流式事件的 HTTP 写入均限时 15 秒。写入超时会结束本次响应，正在发送的会话也会释放占用。向同一个代理进程中的同一条会话并发发送消息时，第二个请求返回 HTTP `409`。

在 Windows 上可运行 `go build -o sessionhub.exe ./local-proxy/cmd/sessionhub` 打包。已用 Linux 上的 Codex CLI `0.171.0` 和本机模拟模型验证命令行及 HTTP 的旧会话读取、流式回复和原 ID 写回，并通过 Windows x64 交叉编译。Windows 真机和网页远程访问仍待验收。

## 计划中的使用场景

昨天你用 Claude Code 复现了一个问题，今天想接着修，却想不起是哪条会话。你可以在 SessionHub 里这样接着聊。

> 继续查昨天那个 bug，断线重连后同一条消息会出现两次。

Auto 根据当前仓库和聊天记录找到昨天的 Claude Code 会话，把这句话发过去。接下来再说“重跑那条失败的测试”，就会沿用同一条会话的上下文。

> 把这个问题交给 Codex 修，带上复现步骤和失败的测试。

Codex 接手修复。你还可以留在 Codex 里问“昨天断线多久才复现？”，SessionHub 会引用 Claude Code 会话里的原消息作答。
