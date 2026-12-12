# SessionHub

在浏览器里找到本机已有的编程助手会话，读完历史后接着聊。回复会写回原会话。

**项目处于原型阶段。** 通过网页、命令行或 HTTP 接口查看和续聊已有的 Codex 会话，也可以试用 [DSH（DeepSeek Harness）接入](#试用本地-dsh-代理)。网页默认仅限本机，可按需开启[局域网访问](#在可信局域网中访问)。源码位于 [`local-proxy/`](local-proxy/)。Claude Code 和自动路由仍在[规划中](docs/TODOs.md)。

## 在浏览器中续聊

[网页](local-proxy/internal/httpapi/web/)随 Go 程序一起打包，无需单独安装前端依赖。在仓库根目录用 Go 1.22 或以上版本启动代理。

```sh
go run ./local-proxy/cmd/sessionhub serve
```

1. 在同一台电脑上打开 [SessionHub](http://127.0.0.1:3210/)。未连接时可浏览只读示例。默认使用 Codex，要连接 DSH，请在启动命令末尾加 `-agent dsh`。对应的 CLI 需要在 `PATH` 上。
2. 复制终端中 `SessionHub bearer token` 后面的值，粘贴到页面底部，点击“连接本机”。如果已设置 `SESSIONHUB_TOKEN`，请使用自己设置的值。启用[启动邮件](#启动时发送登录邮件)后，也可以使用邮件中的一次性登录码。
3. 左侧按工作目录分组。按 `Ctrl + K` 或 `⌘ + K` 搜索已加载的会话，点“加载更多会话”继续翻页。选中会话后可在右上角查看原生 ID 和目录。
4. 确认目标后按 `Enter` 发送，`Shift + Enter` 换行。**发送会向原会话追加消息，可能消耗模型额度。** Codex 逐段显示回复，DSH 等待完整消息。需要创建会话或处理审批时，请回到原应用。

切换会话会保留各自的草稿。刷新会话列表后，若加载到末页仍找不到当前会话，网页会暂停发送和排队，保留原对话与草稿。核对原应用后再刷新列表。**整页刷新或点“断开连接”会清除页面内的令牌与草稿。**

连接、读取列表或手动刷新对话最多等待 60 秒。直接发送最多等 5 分 30 秒。若超时或回复中断，先点右上角“刷新对话”核对写回，网页不会自动重发。

- Codex 直接发送不按请求 ID 去重。若原会话已有这条提问，请避免重复发送。
- DSH 在结果未知时用相同正文重试会沿用请求 ID。若已确认本轮失败、中止或结束后没有文字回复，手动重发会开始新一轮。

### 另一端正在使用 Codex 会话

当原客户端持有写入权时，网页仍能读历史。若发送时 Codex 返回 `already has an active writer`，这条消息尚未提交，网页会保留草稿。

- 希望原客户端继续处理时，点击一次“加入队列”。看到“已加入 Codex 队列”后，保持原会话打开，等待它处理。需要审批时，请回到原客户端操作。
- 希望由网页直接续聊时，先让原客户端释放会话，再点击发送。修改草稿也会收起排队选项。

排队需要支持 `thread/queue/add` 实验接口的 Codex，已用 Linux 上的 Codex CLI `0.177.3` 验证。网页最多等 30 秒接收入队回执，超时会保留草稿。点击排队后的两分钟内，网页会按消息 ID 和原文核对写回。切换到其他会话或将网页放到后台会暂停检查，计时仍会继续。登录失效时停止检查并提示重新连接。若回执丢失或等待超时，请在原客户端核对，或点“刷新对话”。**停止跟踪、刷新页面和关闭网页都不会撤回已入队的消息。**

## 在可信局域网中访问

**HTTP 会明文传输令牌和会话内容。** 只在可信的局域网中开启此模式。持有令牌的设备可以读取会话并发送消息。

在代理电脑的仓库根目录运行以下命令，将 `192.168.1.5` 换成这台电脑的局域网私有 IP。默认端口被占用时，可在命令末尾加 `-listen 127.0.0.1:0` 使用空闲端口。若只想临时测试，可设置 `SESSIONHUB_MAIL_CONFIG=off` 关闭启动邮件。

```sh
go run ./local-proxy/cmd/sessionhub serve -lan 192.168.1.5
```

1. 在同一局域网的手机或电脑上打开终端中 `SessionHub LAN at` 后面的网址，例如 `http://192.168.1.5:3210/`。先看到示例会话就说明网页可达。
2. 核对网址后，粘贴代理的终端令牌或[邮件登录码](#启动时发送登录邮件)，点击“连接代理”。连接后示例会切换到代理所在电脑的会话。
3. 结束时在代理终端按 `Ctrl + C`，两个地址都会停止服务。重新运行不带 `-lan` 的命令可恢复仅限本机访问。

`-lan` 只接受一个私有 IP，端口沿用 `-listen` 的配置，不接受 `0.0.0.0` 或公网 IP。两个入口共用令牌和会话写入限制，代理只接受来自回环或私有 IP 的连接。若本机能打开而其他设备打不开，请检查两台设备之间是否允许互访，以及主机防火墙是否允许该局域网访问指定端口。

## 启动时发送登录邮件

启动邮件默认关闭。安装[腾讯 Agently Mail](https://github.com/Tencent/AgentlyMail) 的 `agently-cli` 后，可复用同一系统用户已授权的工作区。在 Linux 任意目录执行以下命令核对主发件地址，将 `monitor` 换成自己的工作区名。

```sh
AGENTLY_WORKSPACE=monitor agently-cli +me
```

在用户配置目录创建 `sessionhub/startup-mail.json`，只允许当前用户读写。Linux 默认路径为 `~/.config/sessionhub/startup-mail.json`，Windows 使用 `%AppData%\sessionhub\startup-mail.json`。将下面的示例换成实际主发件地址、自己的收件地址和工作区名。

```json
{
  "from": "sender@agent.qq.com",
  "to": "owner@example.com",
  "workspace": "monitor"
}
```

配置生效后，每次 `serve` 成功监听都会核对发件账号，向指定邮箱提交一封含实际网址、端口和一次性登录码的通知。手机访问需启用 `-lan`。**登录码从启动起 10 分钟内可用一次，登录后有效 1 小时。** 邮件中不包含主令牌。断开或整页刷新后请用终端令牌重新连接。

发件失败不会阻止代理启动。如何指定程序路径、切换配置文件、处理授权问题或核对投递结果，见[启动邮件配置](local-proxy/docs/startup-mail.md)。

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

每个代理进程服务一个助手，默认使用 Codex。可在仓库根目录的两个终端分别启动。代理默认只监听本机回环地址，并在终端显示本次启动的令牌。需要固定令牌时，可在启动前设置 `SESSIONHUB_TOKEN`。启用启动邮件时，两个进程会分别发送各自的通知。

```sh
go run ./local-proxy/cmd/sessionhub serve
go run ./local-proxy/cmd/sessionhub serve -agent dsh -listen 127.0.0.1:3211
```

分别打开 [Codex 网页](http://127.0.0.1:3210/) 和 [DSH 网页](http://127.0.0.1:3211/)，使用对应进程的令牌。两个进程提供相同的接口路径。

| 方法 | 路径 | 输入与输出 |
| --- | --- | --- |
| `POST` | `/api/v1/mail-login` | 用 `Authorization: Bearer 登录码` 兑换独立的临时 `token`，无需正文。失效或重复兑换返回 HTTP `401`。 |
| `DELETE` | `/api/v1/mail-login` | 携带本次兑换的临时令牌，主动结束登录。成功返回 HTTP `204`，主令牌不受影响。 |
| `GET` | `/api/v1/sessions` | 可传 `cwd`、`limit`、`cursor`。返回会话列表和下一页游标。 |
| `GET` | `/api/v1/sessions/{id}/history` | 可传 `limit`、`cursor`。返回原会话的历史和下一页游标。 |
| `POST` | `/api/v1/sessions/{id}/messages` | 请求正文为 `{"text":"继续分析昨天的问题"}`。回复逐行返回 JSON 事件。 |
| `POST` | `/api/v1/sessions/{id}/queue` | 仅在 Codex 返回 `active_writer` 后由用户确认，传原始 `text` 和本次冲突返回的 `requestId`。 |

会话接口使用 `Authorization: Bearer TOKEN`，可传主令牌或兑换的临时令牌。发送消息时使用 `Content-Type: application/json`。收到 `turn.accepted` 后继续读取事件，按 `turn/completed` 中的状态或 `turn.error` 判断结果。字段、示例、状态码和重试条件见[会话 HTTP 接口](docs/reference/session-api.md)。

## 网页回归测试

在仓库根目录运行 `go test -count=1 ./...`，可检查内嵌页面、双地址监听、模拟启动邮件、登录与排队。安装 Node.js 和 Playwright 后，还可以用[浏览器脚本](local-proxy/scripts/test-web.cjs)检查手机与桌面布局、历史分页、草稿、排队及断线重试。

[网页与局域网验收](docs/testing/web-session-roundtrip.md)提供可复跑命令、独立测试端口、跨设备操作和实测记录。自动回归使用临时服务，关闭或模拟真实发信。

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
