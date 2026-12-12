# SessionHub

Manage conversations across AI assistants and coding agents.

**项目处于原型阶段。** Go 本机代理通过命令行和本地 HTTP 接口读取、续聊 Codex 会话，也提供实验性的 [DSH（DeepSeek Harness）接入](#试用本地-dsh-代理)。源码位于 [`local-proxy/`](local-proxy/)。Claude Code、跨设备访问和自动路由仍在[规划中](docs/TODOs.md)。

## 试用本地 Codex 原型

从源码运行需要 Go 1.22 或以上版本。让 `codex` 在 `PATH` 上可用，续聊会沿用本机 Codex 的账号和配置。在 SessionHub 仓库根目录运行以下命令，将 `SESSION_ID` 换成列表中的 ID。

```sh
go run ./local-proxy/cmd/sessionhub list
go run ./local-proxy/cmd/sessionhub history SESSION_ID
go run ./local-proxy/cmd/sessionhub send SESSION_ID "继续分析昨天的问题"
```

`list` 显示未归档的会话，使用 `-cwd` 可按工作目录筛选。`list` 和 `history` 都返回 `nextCursor`，用 `-cursor` 翻到下一页。`send` 按原会话 ID 续聊，逐行返回 JSON 事件，最终状态见 `turn/completed`。需要交互确认时，本地代理直接向 Codex 返回拒绝或错误。在 Windows 上可通过 `-codex` 指定原生 `codex.exe` 路径，命令选项放在会话 ID 前面。

## 试用本地 DSH 代理

使用创建原会话的系统用户和 `DSH_HOME`，确保 `dsh` 在 `PATH` 上。已验证的版本是 `0.2.2-rc.5`。也可在命令中加 `-dsh` 指定启动器路径，Windows 支持原生程序和 npm 的 `dsh.cmd`。从仓库根目录运行，将 `SESSION_ID` 换成列表返回的原生 ID。

```sh
go run ./local-proxy/cmd/sessionhub list -agent dsh
go run ./local-proxy/cmd/sessionhub history -agent dsh -limit 10 SESSION_ID
go run ./local-proxy/cmd/sessionhub send -agent dsh -request-id followup-001 SESSION_ID "继续昨天的问题"
```

代理通过本机 DSH Web Host 读取旧会话。列表和历史都支持 `-limit` 和 `-cursor`。历史按轮次从新到旧排列，每轮保留用户和助手的文本，省略工具记录、系统提示和附件。

列表按 DSH 记录的当前工作目录 `cwd` 筛选，命令行选项为 `-cwd`。如果会话切换过目录，列表还会显示不同的创建目录 `originalCwd`。代理在提交新消息前核对当前目录，并在 `turn.accepted` 中返回 `cwd`。找不到会话或当前目录不可用时，代理会报错并停止提交。

一次新提问使用一个新的 `-request-id`。断线重试时保留相同的会话 ID、请求 ID 和原文。已完成的请求会直接返回原轮次的回复，后续轮次等待输入也不影响重试。改写问题后请换一个请求 ID。省略时代理会自动生成，收到 `turn.accepted` 后可从中读取 `requestId`。需要在收到回执前也能重试时，请提前指定。

## 启动本地 HTTP 接口

每个代理进程服务一个助手，默认使用 Codex。可在仓库根目录的两个终端分别启动。代理只监听本机回环地址，并在终端显示本次启动的令牌。需要固定令牌时，可在启动前设置 `SESSIONHUB_TOKEN`。

```sh
go run ./local-proxy/cmd/sessionhub serve
go run ./local-proxy/cmd/sessionhub serve -agent dsh -listen 127.0.0.1:3211
```

第一个进程默认监听 `127.0.0.1:3210`。两者使用相同的接口路径。

| 方法 | 路径 | 输入与输出 |
| --- | --- | --- |
| `GET` | `/api/v1/sessions` | 可传 `cwd`、`limit`、`cursor`。返回会话列表和下一页游标。 |
| `GET` | `/api/v1/sessions/{id}/history` | 可传 `limit`、`cursor`。返回原会话的历史和下一页游标。 |
| `POST` | `/api/v1/sessions/{id}/messages` | 请求正文为 `{"text":"继续分析昨天的问题"}`。回复逐行返回 JSON 事件。 |

各接口接收 `Authorization: Bearer TOKEN`。发送消息时使用 `Content-Type: application/json`。`turn.accepted` 表示上游已接收请求，`turn/completed` 的状态表示最终结果。开始回复后，若代理在收到 `turn/completed` 前遇到上游错误，会发送 `turn.error`。JSON 响应与每条流式事件的 HTTP 写入均限时 15 秒。写入超时会结束本次响应，正在发送的会话也会释放占用。同一个代理进程对同一会话只允许一次写入，新消息并发提交时返回 HTTP `409`。此时仍可用原请求 ID 和原文取回 DSH 已完成的回复。

DSH 的请求正文可带 `requestId`，例如 `{"text":"继续昨天的问题","requestId":"followup-001"}`。该字段为 1 至 128 字节的字符串，不能有首尾空白或换行。Codex 暂不支持该字段。DSH 在确认原会话写回后按完整消息返回 `item/completed`，最后发出 `turn/completed`。这条路径暂不逐字推送，也不代答审批。收到 `turn.error` 时可通过其中的 `requestId` 核对原请求。

DSH 模型出错时，`turn.error` 和历史轮次会保留上游提供的 `errorCode`。`AUTH` 提示检查 DSH 模型凭据，`INVALID_REQUEST` 提示检查输入和模型设置。收到 `input-required` 时，请在 DSH 中处理问题或审批。

DSH 返回 HTTP `409` 且错误包含 `session/writer-held` 时，保留原请求，关闭持有会话的另一个 DSH 进程后重试。代理的 Web Host 也可能持续占用写过的会话，需要切回桌面端时先停止对应的 `serve` 进程。Web Host 意外退出时，代理会停止监听并以非零状态退出。用原启动命令重启代理，核对历史后按需重试。若使用自动生成的令牌，请改用新令牌。

## Windows 验收

在 Windows 上从仓库根目录运行 `go build -o sessionhub.exe ./local-proxy/cmd/sessionhub` 打包。DSH 的独立测试使用临时会话，步骤见 [DSH 续聊实验](docs/testing/dsh-session-roundtrip.md#自动回归测试)。

在 Linux 和 Wine 11 中已验证 Codex CLI `0.177.3` 的原会话读写。Wine 测试使用 Windows x64 版代理和 Codex、独立的 `CODEX_HOME` 与本机模拟模型。为避开 Wine 首次创建安装 ID 时的文件锁错误，测试预先写入了临时安装 ID。验收脚本由 Linux PowerShell 7 驱动。Windows 真机、真实账号和网页远程访问仍待验收。

### 在 Windows 上验证 Codex 旧会话

将 [PowerShell 验收脚本](local-proxy/scripts/test-windows-codex.ps1) 和打包好的 `sessionhub.exe` 放在同一目录，从该目录运行。

```powershell
.\test-windows-codex.ps1 -ProxyPath .\sessionhub.exe
```

从列表里选一条已有历史且可以追加测试消息的会话。也可以传 `-SessionId` 直接指定。若 Codex 无法从 `PATH` 找到，可以用 `-CodexPath` 指定原生 `codex.exe` 路径。

脚本会通过 CLI 和本机 HTTP 分别列出会话、读取历史并发送一条测试消息。脚本按事件流中的 `turnId` 核对原会话写回，要求两轮 ID 不同、状态均为 `completed`、每条测试消息只出现一次且随后有助手回复。续聊前的最近一轮也必须仍能读到。完整通过时，原会话会新增两轮对话，终端最后显示 `PASS SessionHub acceptance`。HTTP 验收使用临时端口，脚本结束时会停止它启动的服务。

只想检查验收脚本的判断逻辑时，在仓库根目录运行 [PowerShell 回归测试](local-proxy/scripts/test-windows-codex.Tests.ps1)。它使用模拟事件和历史，无需安装 Codex，也不会写入会话。

```powershell
.\local-proxy\scripts\test-windows-codex.Tests.ps1
```

## 计划中的使用场景

昨天你用 Claude Code 复现了一个问题，今天想接着修，却想不起是哪条会话。你可以在 SessionHub 里这样接着聊。

> 继续查昨天那个 bug，断线重连后同一条消息会出现两次。

Auto 根据当前仓库和聊天记录找到昨天的 Claude Code 会话，把这句话发过去。接下来再说“重跑那条失败的测试”，就会沿用同一条会话的上下文。

> 把这个问题交给 Codex 修，带上复现步骤和失败的测试。

Codex 接手修复。你还可以留在 Codex 里问“昨天断线多久才复现？”，SessionHub 会引用 Claude Code 会话里的原消息作答。

DSH 实验验证一个跨设备场景。用户从另一台设备打开 Windows 上已有的 DSH 会话，查看原消息并发一句追问，再回到 DSH 确认同一条会话已更新。详见 [DSH 续聊实验](docs/testing/dsh-session-roundtrip.md)。
