# SessionHub 会话 HTTP 接口

基础路径为 `/api/v1`，例如下表中的 `POST /mail-login` 对应 `POST /api/v1/mail-login`。以下默认描述直连模式。[统一后端](#统一后端)沿用这些业务接口，另有来源、登录和分页约定。每个本机代理进程只服务一个助手，默认使用 Codex。连接到同一助手和数据目录的多个进程可能看到同一批原生会话。浏览器登录、登录码、临时令牌、排队确认和代理的并发写入限制按进程管理。启动方法见 [README](../guides/usage.md#启动本地-http-接口)。

## 统一后端

在仓库根目录运行 `go run ./server/cmd/sessionhub-server -config FILE`，或编译后运行 `sessionhub-server`。启动及连接示例见[从一个网页连接多台代理](../guides/usage.md#从一个网页连接多台代理)。

| 参数或配置 | 行为 |
| --- | --- |
| `-config FILE` | 必填。启动时读取一个对象，唯一字段 `proxies` 是数组，允许 0 至 64 条。修改后需重启。 |
| `-listen HOST:PORT` | 默认 `127.0.0.1:3220`。明文监听只允许回环 IP。启用 TLS 后可填本机的 IP 或能解析到监听地址的主机名。启动邮件保留该名称并使用实际端口。 |
| `-tls-cert FILE` 和 `-tls-key FILE` | 成对指定证书链与私钥，启用 HTTPS 和 WSS。跨机器连接需要可信证书和匹配的主机名。 |
| `-db FILE` | 默认为配置文件同目录的 `sessionhub.db`。SQLite 保存当前代理标识、显示名、助手和最近连接时间。重新加载配置时移除不再配置的记录。可用 `:memory:` 做临时验证。 |
| 后端环境变量 `SESSIONHUB_TOKEN` | 网页与 HTTP 客户端使用的主令牌，必填。启用启动邮件时仍需设置。 |
| `-startup-mail` | 默认关闭。开启后按[启动邮件配置](../../local-proxy/docs/startup-mail.md)读取用户配置或 `SESSIONHUB_MAIL_CONFIG` 指定的绝对路径。每次成功启动尝试发送实际网址及登录凭据。指定 `-mail-key-file` 时发送该文件中的长期网页密钥，否则发送一次性登录码。`off` 或监听通配地址（如 `0.0.0.0`、`::`）时跳过发信。 |
| `-mail-key-file FILE` | 启用[长期网页密钥](../../local-proxy/docs/startup-mail.md#统一后端的长期网页密钥)，独立于发信开关。用绝对路径指定普通文件，Unix 下仅当前用户可访问。显式传空路径或校验失败会阻止启动。文件内容为 `SHK-` 加 64 个小写十六进制字符（32 个随机字节），须与主令牌及各代理连接令牌不同。启动时读取，密钥无自动过期时间，更改后需重启。 |
| 本机代理 `serve -server URL -proxy-id ID` | 两个参数配套使用，URL 为 `wss://主机:端口` 或 `ws://回环IP:端口`，不带凭据、查询或片段。保留原直连入口。未设置时仅直连。 |
| 本机代理环境变量 `SESSIONHUB_PROXY_TOKEN` | 仅用于主动连接统一后端，值对应下表中的 `tokenEnv` 指向的变量。与本机直连登录令牌分开。连接令牌和后端主令牌均至少 32 个可见 ASCII 字符，不含空格，使用不同随机值。 |

统一入口的 `/browser-session` 响应带有 `X-SessionHub-Mode: unified`。网页根据 `X-SessionHub-Mail-Login` 显示[登录指引](#登录与连接)。该响应头不代表邮件已经投递。登录后可访问所有接入来源。后端重启会清空浏览器登录，代理单独重连不影响后端登录。

| `X-SessionHub-Mail-Login` | 主令牌以外的登录方式 |
| --- | --- |
| `persistent` | 长期网页密钥 `SHK-` 仅可用于 `POST /browser-session`，可反复登录。不能用它直接请求业务接口、兑换 `/mail-login` 临时令牌或建立代理连接。关闭发信和发信失败都不会使它失效。 |
| `enabled` | 一次性登录码 `SHM-` 可通过 `POST /browser-session` 或 `POST /mail-login` 兑换一次。发信失败会撤销本次登录码及其签发的临时登录。该响应头不保证登录码仍有效。 |
| 未返回 | 未启用邮件登录凭据。 |

每条注册配置必须提供下列四个字符串字段。每个代理 ID 和助手组合只能注册一次。

| 字段 | 取值 |
| --- | --- |
| `proxyId` | 1 至 64 个 ASCII 字母、数字、下划线或连字符，首字符为字母或数字。稳定标识一台机器，避免重新分配给另一台机器。 |
| `name` | 非空显示名，不含首尾空白或控制字符。同一台机器的所有助手共用名称，不同机器使用不同名称。 |
| `agent` | `codex` 或 `dsh`，须与本机进程一致。 |
| `tokenEnv` | 后端读取连接令牌的环境变量名。仅含 ASCII 字母、数字、下划线，不能以数字开头。配置文件中只填变量名。 |

[连接入口](../../server/internal/gateway/gateway.go)为 `GET /api/v1/connect/{proxyId}/{agent}` 的 WebSocket 升级，使用该来源专用的 Bearer 令牌。认证失败返回 `401`，已有同一来源在线时新连接返回 `409`。连接成功后每 20 秒进行心跳检查，65 秒没有收到对端心跳或应答会关闭连接。本机代理按 1 至 30 秒退避重连。后端只转发[明确允许的业务操作](../../internal/bridge/bridge.go)，不转发浏览器凭据。一次请求只走一个连接，断线后不会在新连接上重放。

- 统一入口的 `GET /projects` 和 `GET /sessions` 附加 `proxies` 数组。每项有 `proxyId`、`name`、`agent`、`online`、可选的 `lastConnectedAt`（Unix 秒）与本次读取的 `error`。离线和无代理都可返回 HTTP 200。并发读取最多等 5 秒，单个来源失败时返回其余结果。在线只表示连接已建立。
- 助手、项目、会话和 `session.created` 另带 `proxyId`、`proxyName`、`nativeId`。后端按代理、助手、资源类型和原生 ID 生成稳定的全局 ID。助手的新建标识和列表的 `historyProjectId` 都按项目资源编码。后续请求使用返回的全局 ID，不解析、不拼接。历史、排队回执和事件中的 `sessionId` 以及事件的 `params.threadId` 使用全局会话 ID。`turnId`、`requestId` 和 `queueId` 保留原值。历史按需读取，后端数据库不保存会话正文或令牌。
- 统一会话列表的 `limit` 为 1 至 1000，默认 25。按在线来源分摊每页条数，每个来源独立翻页，**页内**按更新时间降序排列。可能不足一页，继续以 `nextCursor` 为准。未轮到的来源下页优先。翻页时单个在线来源读取失败，会保留其位置供下次翻页再试一次。再次失败或离线后，从首页刷新即可重新发现。历史仍用所选来源自己的游标。
- 统一入口限制每个来源的单次列表响应为 8 MiB，单次历史响应为 64 MiB，单条流事件为 16 MiB。历史过大时可减小 `limit` 或用 `view=messages`。单连接最多 32 个并发操作，读取过慢、单个请求积压超过 2 MiB 时中断该请求。
- 目标缺失或资源类型不符返回 `404`。收到 `503` 且 `code=proxy_offline` 表示请求未发给本机代理。收到 `502 proxy_interrupted` 或流在终态前中断，发送结果可能未知，应核对历史。占用提示、用户确认排队及 DSH 重试 ID 规则与直连相同。

## 登录与连接

[网页入口](../../web/embed.go)与 [API 处理器](../../local-proxy/internal/httpapi/handler.go)在[启动时](../../local-proxy/cmd/sessionhub/main.go)组合。构建网页后，`GET /` 和 `GET /web/` 返回同一入口，`/web/` 下的静态文件可直接读取。开发时可用 [Vite 转发同源请求](../guides/usage.md#单独开发网页)。未登录时显示登录页，可主动选择浏览只读示例。项目和会话数据均需登录。凭据不放在 URL 中。代理使用 HTTP，局域网访问仅适用于可信网络。

网页向同一来源的 `/browser-session` 和后续业务请求添加 `X-SessionHub: web`。若请求带有 `Origin`，它必须与代理来源一致。若带有 `Sec-Fetch-Site`，值必须为 `same-origin`。浏览器通过 Cookie 恢复登录。其他客户端可直接在项目和会话请求头传 `Authorization: Bearer TOKEN`，其中 `TOKEN` 为主令牌或通过 `/mail-login` 换取的临时令牌。显式传入无效 Bearer 时，即使已有 Cookie 也返回 `401`。

| 方法与路径 | 请求 | 成功结果 |
| --- | --- | --- |
| `GET /browser-session` | 由同源浏览器携带已有 Cookie | 有效时返回 `200` 和 `{"connected":true}`，否则返回 `204` |
| `POST /browser-session` | 以 Bearer 传主令牌、一次性登录码或统一后端的长期网页密钥，无需正文 | 返回 `200` 和 `{"connected":true}`，通过 `Set-Cookie` 建立登录，响应正文不含令牌 |
| `DELETE /browser-session` | 携带当前浏览器 Cookie | 返回 `204`，撤销当前登录并清除 Cookie，不影响其他设备 |
| `POST /mail-login` | 仅接受一次性登录码作为 Bearer 值，无需正文 | HTTP `200`，JSON 的 `token` 字段是临时令牌 |
| `DELETE /mail-login` | 用上一步的临时令牌作为 Bearer 值 | HTTP `204`，无正文，临时登录失效 |

浏览器登录的 Cookie 使用 `HttpOnly`、`SameSite=Strict` 和 `Path=/api/v1/`，名称按监听端口区分。HTTPS 下还会设置 `Secure`。使用主令牌或长期网页密钥登录时，每次签发独立凭据，固定有效期 7 天。一次性登录码登录有效 1 小时。读取、刷新和重开网页均不延长有效期。更换浏览器或地址后需重新登录。提供网页的进程重启会清空所有浏览器登录。

一次性登录码以 `SHM-` 开头，只能用于兑换，不能直接读取会话。两个兑换接口共用一次机会。从发信进程启动起 10 分钟内可兑换一次，临时令牌自兑换起有效 1 小时。未启用一次性登录码、登录码无效、过期或已使用时，用该码兑换会返回 `401`。发信进程退出会使旧登录码和临时令牌失效。直连代理默认每次启动时重新生成主令牌。显式设置的 `SESSIONHUB_TOKEN` 在配置不变时仍可使用。详情见[启动邮件配置](../../local-proxy/docs/startup-mail.md)。

## 可选项目与新建会话

`GET /projects` 返回可新建独立会话的 `assistants` 和按[启动配置](../guides/usage.md#配置可新建会话的项目)排序的可用 `projects`。每次读取会核对预设目录。被移走或替换的目录从结果中暂时移除，原目录恢复后重新列出。单个代理服务一个助手，统一入口合并各在线来源。没有可用项目时 `projects` 为空数组，仍可使用助手入口。旧版代理可能不返回 `assistants`。

```json
{
  "assistants": [
    {"id":"independent","name":"Codex","agent":"codex","cwd":"","independent":true}
  ],
  "projects": [
    {"id":"6562b17e5aad7cf31fbead466282239a","name":"demo","agent":"codex","cwd":"/work/demo"}
  ]
}
```

选择入口只打开网页草稿。发送首条消息时，根据下表选择一个标识，编码为单个路径段并请求 `POST /projects/{id}/sessions`。

| 入口 | `{id}` 取值 | 代理处理方式 |
| --- | --- | --- |
| 独立会话 | `GET /projects` 中的 `assistants[].id` | 此时 `cwd` 为空。请求通过校验后，代理在本机用户的 `~/.sessionhub/codex/` 或 `~/.sessionhub/dsh/` 下新建 `YYYYMMDD-24位十六进制随机数` 目录。 |
| 历史项目“＋” | `GET /sessions` 中的 `sessions[].historyProjectId` | 代理重新查询未按目录筛选的原生列表，核对普通会话和当前目录。代理重启后应重新获取列表。 |
| 配置项目“＋” | `GET /projects` 中的 `projects[].id` | 代理核对目录仍是启动时指定的目录。相同来源和路径同时存在配置和历史记录时，网页优先使用配置。 |

使用 `Content-Type: application/json`，正文是大小不超过 1 MiB 的单个 JSON 对象，可传 `text`、[图片标识](#图片上传)、[进度开关](#运行状态与操作记录)、[恢复开关](#长任务与连接心跳)和[审批开关](#工具审批)。不含图片时必须提供非空白文本。不传查询参数、路径、原会话 ID 或 `requestId`。

```json
{"text":"检查项目结构"}
```

代理用 Codex 的 `thread/start` 或 DSH 的 `session/create` 创建原生会话，核对助手实际打开的目录后发送首条消息。流式响应首行的 `session.created` 表明新 ID 已分配。独立会话带 `independent: true` 和实际的 `cwd`。项目会话省略该标记。

```json
{"type":"session.created","sessionId":"new-session","cwd":"/home/demo/.sessionhub/codex/20261213-0123456789abcdef01234567","independent":true}
```

- Codex 在同一条 App Server 连接上提交首轮。DSH 的 `session.created` 还包含代理生成的 `requestId`。首轮提交前也可能出现 `turn.error`，需继续读取下文的[发送事件](#直接发送)。
- 后续发送使用新 `sessionId` 调用 `POST /sessions/{id}/messages`。DSH 首轮结果不确定时，可按[重试约定](#dsh-重试与失败)向该原生会话提交原文和同一请求 ID。
- 创建接口每次调用都可能新建会话。若在收到 `session.created` 前断线，先刷新列表、核对历史，不要自动重试创建。收到 ID 也不表示首轮已接受或已持久化。
- 历史项目创建返回 HTTP `502` 或 `504` 且正文含 `"code":"history_check_failed"` 时，代理在核对原生历史时已中止，尚未调用助手创建会话。刷新列表后可手动重试。仅凭 HTTP 状态码无法确认是否已经创建。

## 列表与历史

| 请求 | 参数 | 返回字段 |
| --- | --- | --- |
| `GET /sessions` | 可选 `cwd`、`limit`、`cursor` | `sessions`、`nextCursor` |
| `GET /sessions/{id}/history` | 可选 `limit`、`cursor`、`view`、`model`、`images` | `sessionId`、`turns`、`nextCursor` |

从列表取 `id`，编码为一个 URL 路径段。直连返回原生 ID，统一后端返回全局 ID。不要用标题或目录作 ID。以下参数只适用于上表对应的接口。

| 参数 | 取值与行为 |
| --- | --- |
| `cwd` | 省略时不按目录筛选。相对路径按代理进程的工作目录解析，远程调用建议传代理电脑上的绝对路径。 |
| `limit` | 省略或为空时默认 25。HTTP 层接受 1 至 2147483647 的十进制整数。列表按会话计数，历史按轮次计数。 |
| `view` | 仅用于历史。省略时默认保留现有轮次结构。`view=messages` 返回轮次 ID、状态、结束时间、错误摘要、用户和助手文字及相关回执 ID、可用的[操作摘要](#运行状态与操作记录)，保留图片类型标记，省去工具输出及图片数据。其他非空值返回 `400`。 |
| `model` | 历史首页用 `view=messages&model=1` 可请求 DSH 补查模型信息。普通精简轮询不补查。 |
| `images` | 历史接口传 `images=only` 时，保留轮次标识、用户消息顺序、回执和图片，省略文字正文、工具和助手消息。使用对应文字页的 `cursor` 和 `limit`，不能与 `view=messages` 同传。 |
| `cursor` | 首页省略。翻页时保留原筛选条件，将同一接口上页的 `nextCursor` 原样作为查询参数值进行 URL 编码。返回 `null` 表示已到末页。列表和历史的游标不可混用。 |

以会话 `session-a` 的最新 25 轮为例，客户端可分两次请求，先显示文字，再按需取图。实际使用时将 `session-a` 替换为列表返回并编码后的 ID。

```http
GET /api/v1/sessions/session-a/history?limit=25&view=messages
GET /api/v1/sessions/session-a/history?limit=25&images=only
```

- DSH 首页需要补查模型时，在第一条请求后加 `&model=1`。文字页没有图片标记时可跳过第二条请求。
- 翻页取图要复用请求该文字页时传入的 `cursor`。该页返回的 `nextCursor` 指向更早的一页。
- 两次请求之间可能有新消息写入。合并时按会话、轮次 ID 和轮内用户消息顺序定位，核对可用的回执 ID 和图片数量。无法匹配时保留占位，避免把其他消息的图片按页内行号填入当前对话。

列表项格式如下。时间戳 `updatedAt` 的单位是秒。DSH 切换工作目录后，`cwd` 是当前目录，`originalCwd` 表示不同的创建目录。代理按创建目录识别 DSH 独立会话。独立会话带 `independent: true`，不提供 `historyProjectId`。可在原目录新建的普通历史会话会返回 `historyProjectId`。只读、待升级、保留目录和目录失效的历史记录不会提供该标识。

```json
{
  "sessions": [
    {
      "id": "session-a",
      "agent": "dsh",
      "title": "验证分页",
      "cwd": "/work/demo/src",
      "historyProjectId": "history-0123456789abcdef0123456789abcdef",
      "originalCwd": "/work/demo",
      "modelProvider": "example",
      "updatedAt": 1720000000
    }
  ],
  "nextCursor": null
}
```

`turns` 从新到旧排列，每轮内的 `items` 按原顺序排列。按时间正序展示时，只需反转轮次，较早的分页放在已有内容前面。客户端应核对返回的 `sessionId`。

- Codex 的列表项、`session.created` 和 `turn.accepted` 在可用时带有只读的 `model`（模型标识）和 `reasoningEffort`（推理强度，如 `high`）。它们来自当前或最近持久化的会话配置，未知时省略。`modelProvider` 仅标识供应商。创建和发送请求均不接受模型或强度参数。
- Codex 返回原始轮次。列表请求限定来源为 `cli`、`vscode`、`exec` 和 `appServer`，以更新时间排序。
- DSH 列表由代理按当前目录筛选后分页。历史由代理跨事件页拼成轮次，保留用户和助手文本及可用的用户图片。用户消息的 `requestId` 来自 DSH 记录，可用于核对重试。分支继承的父会话消息可以阅读，但不能作为本分支的发送回执。
- DSH 列表项按需返回三个布尔字段，值为假时省略。`blank` 表示空白会话，`readOnly` 表示只读子会话，`requiresMigration` 表示需先在 DSH 中完成格式升级。子会话与待升级会话都不能直接发送。读取子会话仍传它自己的 ID，代理从 DSH 列表查找直接父会话。普通分支不受子会话限制。
- DSH 列表中的 `modelProvider`、`model` 和 `reasoningEffort` 取自上次使用记录，不能据此指定下一轮配置。列表可能只有缓存摘要。读取非空历史首页时，代理最多再等 1 秒查询原生记录，在响应顶层补充可用字段。查询失败不影响历史返回。指定非空 `cursor`、`images=only` 或未带 `model=1` 的 `view=messages` 时跳过补查。
- DSH 列表项和历史首页中的可选整数 `modelSeq` 来自原生 `sequenced` 记录的 `asOfSeq`。只在同一连接的同一会话内比较，序号较大的模型记录较新。缓存摘要省略此字段。合并时用同一份记录更新模型、供应商和推理强度。新记录未指定强度时清除旧值。

例如，`GET /api/v1/sessions/session-a/history?limit=1` 可以返回下面这页 DSH 历史。

```json
{
  "sessionId": "session-a",
  "turns": [
    {
      "id": "dsh-5",
      "status": "completed",
      "items": [
        {"type":"userMessage","requestId":"followup-001","content":[{"type":"text","text":"继续检查分页测试"}]},
        {"type":"agentMessage","text":"检查完成"}
      ]
    }
  ],
  "nextCursor": null
}
```

## 助手回复中的文件

直连与统一后端使用相同的两步读取流程。沿用[登录与连接](#登录与连接)中的凭据。以下示例使用占位会话 ID 和文件 ID。

1. 请求 `GET /sessions/{id}/history?view=messages`。Codex 和 DSH 的轮次可以包含 `files` 数组，每项有 `id`、`name`、`kind` 和字节数 `size`，不含文件内容。每轮最多 8 个，`kind` 为 `markdown`、`pdf`、`code` 或 `text`。没有可读文件时可以省略数组。图片视图不返回文件卡片。可选的 `targets` 数组记录本轮中指向该文件的已核验路径写法，使用正斜杠，已解码并去掉片段和开头的 `./`。例如正文指向 `./docs/report.md` 时可返回 `"targets":["docs/report.md"]`。仅在本轮唯一匹配时启用正文预览，缺少字段时不要根据文件名猜测。
2. 请求 `GET /sessions/{id}/files?id={fileId}`。仅传一个由代理签发的 64 位小写十六进制 ID，不传文件名或路径。统一后端使用全局会话 ID，文件 ID 原样传递。成功时返回 HTTP `200` 和 JSON 对象，`data` 为原文件的标准 Base64 编码，无 data URL 前缀，解码后最多 10 MiB。

```json
{
  "sessionId": "session-a",
  "id": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "name": "report.md",
  "kind": "markdown",
  "size": 4,
  "data": "IyBPSw=="
}
```

客户端应核对会话、文件 ID、名称、类型和实际字节数。文件 ID 只在签发它的代理和会话下使用，不能代替登录。代理重启后应重新读取历史。目标不可用时不要尝试拼接路径。文件访问范围见[使用指南](../guides/usage.md#查看助手回复中的文件)。

请求缺少 ID、重复传 ID 或增加其他查询参数返回 `400`。文件已变更、已删除、引用消失、代理签发记录过期或无法核实授权时返回 `404`。刷新历史可取得仍符合条件的文件的新 ID。代理每次只保留最近签发的 2048 个 ID。重新验证时最多查 10 页会话列表、从原游标起查 4 页历史，超过查找范围时也可能需要重新加载对应历史页。

## 图片上传

在首条消息前请求 `POST /projects/{id}/images`，续聊前请求 `POST /sessions/{id}/images`。使用与提交消息相同的目标 ID、认证和 JSON 请求头。按顺序拆分一张图片的完整 ASCII data URL，每段最多 768 KiB，最多 48 段。网页默认每段 384 KiB。若统一后端在转发前明确拒收分块（400 对应 `invalid_body` 或 `upload_interrupted`，408 对应 `upload_timeout`，413 对应 `upload_too_large`），网页从上次确认的偏移量改用 64 KiB 分块，将 JSON 编成 UTF-8 字节后提交。本次上传只降一次，未收到回执或回执不匹配时停止上传，不自动提交消息。首段示例如下。

```json
{"offset":0,"data":"data:image/png;base64,iVBORw0KGgo"}
```

成功返回 HTTP 200、随机 `imageId` 和已接收的字节数 `offset`。后续每段携带上次返回的两个字段及本段 `data`。第一段起 5 分钟内用 `imageIds` 数组按图片顺序提交消息。代理按项目或会话隔离暂存，进程重启后失效。单个代理最多暂存 128 个上传、32 MiB 编码数据。标识只供一次提交，提交失败后重新上传。DSH 重试同一请求时保持原 `requestId`、文本、图片内容与顺序。不能向排队接口附图。

每条消息最多 4 张 JPEG、PNG 或 WebP。每张解码后文件最多 2 MiB，总计最多 4 MiB，每边最多 8192 像素，像素总数每张最多 16777216。仅有图片时补充文本“请查看图片。”。代理在提交前验证格式与像素，不接受远端 URL 或本地路径。

完整历史的用户消息可含 `type=image`，可预览时附带 `url`。DSH 每页最多尝试读取 64 个引用，预算为 8 MiB 和 3 秒，读不到的图片保留占位。Codex 多轮历史超过 24 MiB 时会减小页长重新读取，以实际返回的游标翻页。单轮不能拆分。

## 直接发送

`POST /sessions/{id}/messages` 和下文的 `POST /sessions/{id}/queue` 均要求 `Content-Type: application/json`。正文须为单个 JSON 对象，大小上限为 1 MiB，支持 `text` 和 `requestId`。仅直接发送支持附加 `imageIds` 、[进度开关](#运行状态与操作记录)、[恢复开关](#长任务与连接心跳)和[审批开关](#工具审批)，不含图片时 `text` 必须有非空白字符。以下直接发送请求会向原会话追加消息，可能消耗模型额度。

```json
{"text":"继续检查分页测试"}
```

DSH 可额外提供 `requestId`，建议在发送前为每条新消息生成一个唯一值，便于在回执丢失时重试。省略时由代理生成。显式提供时必须是 1 到 128 字节的字符串，不含首尾空白或换行。Codex 的直接发送不接受此字段。

```json
{"text":"继续检查分页测试","requestId":"followup-001"}
```

代理开始返回事件时，HTTP 状态为 `200`，类型为 `application/x-ndjson`。按换行解析 JSON，网络数据块可能从一个字符或一行中间分开。下例展示 DSH 成功回复的事件序列。

```jsonl
{"type":"turn.accepted","sessionId":"session-a","requestId":"followup-001","cwd":"/work/demo/src"}
{"type":"dsh.event","sessionId":"session-a","turnId":"dsh-5","requestId":"followup-001","method":"item/completed","params":{"threadId":"session-a","turnId":"dsh-5","item":{"type":"agentMessage","text":"检查完成"}}}
{"type":"dsh.event","sessionId":"session-a","turnId":"dsh-5","requestId":"followup-001","method":"turn/completed","params":{"threadId":"session-a","turn":{"id":"dsh-5","status":"completed"}}}
```

| 信号 | 客户端处理 |
| --- | --- |
| `type=turn.accepted` | 记录 `sessionId` 和可用的 `cwd`。Codex 此时返回 `turnId`，DSH 返回 `requestId`。重放已结束的 DSH 请求也会先收到此事件。 |
| `method=item/agentMessage/delta` | 将 Codex 的 `params.delta` 追加到当前回复片段。 |
| `method=item/completed` | 对 `agentMessage` 使用完整正文替换同一项的增量，避免重复显示。DSH 按完整消息返回。 |
| `method=turn/completed` | 核对目标轮次和 `params.turn.status`。只有 `completed` 表示本轮成功结束。 |
| `type=turn.error` | 读取 `message`，结合可用的 `requestId`、`turnId` 和 `errorCode` 判断下一步。 |

Codex 的原生通知使用 `type=codex.event`，会话和轮次标识在 `params` 内。失败的 Codex 轮次也可能以 `turn/completed` 结束，此时检查 `params.turn.status` 和 `params.turn.error`。DSH 在确认轮次已失败、中止或没有文字回复时以 `turn.error` 结束。

收到完整的结束事件后，即使连接在响应收尾时断开，也应以该事件为准。若没有结束事件，先查询历史。Codex 直接发送不按请求 ID 去重，自动重发可能导致原会话重复写入。

网页将 Codex 在 `turn.accepted` 事件中返回的 `turnId` 与同一会话历史中的轮次 `id` 对照，同时核对用户消息原文。匹配且状态为 `completed` 时清空仍未编辑的输入。只有正文相同、缺少轮次 ID 或仍缺少结束记录时，不能确认成功。明确收到 `turn/completed` 且状态为 `failed` 或 `interrupted` 后保留输入，允许手动重试。

Codex 的 `turn/start` 可能在代理取得轮次 ID 前已经执行。此时 HTTP `502`、`504` 或新建会话后的 `turn.error` 都可能意味着结果未知。网页保留输入，等待用户核对。已收到 `session.created` 时，重试仍使用该事件返回的会话 ID。

## 运行状态与操作记录

列表项的可选字段 `runStatus` 表示最近一次查询时的状态。取值为 `running`、`approval`、`waiting`、`queued`、`failed`、`stopped` 或 `idle`。助手仅提供其中一部分，缺失表示未知。例如 Codex 的 `notLoaded` 不代表空闲。列表状态不能用于授权停止或审批。

当 `GET /projects` 返回 `activity: true` 时，新建和直发可以传 `"activity": true`。统一入口还需核对目标来源的 `proxies[].activity`。默认关闭，排队不支持开启。开启后，Codex 通知精简为正文增量、完整助手消息及轮次结果。两种助手都可能在 `turn.accepted` 与终态之间发送以下事件。

```json
{"type":"turn.activity","sessionId":"session-a","requestId":"followup-001","activity":{"id":"dsh-tool-8","kind":"command","label":"运行 git","status":"completed","durationMs":234}}
```

- 示例为 DSH，Codex 用 `turnId` 代替 `requestId`。先核对会话和发送确认，再按本轮的 `activity.id` 更新同一项。工具完成不表示整轮完成。
- `kind` 为 `command`、`file`、`search` 或 `tool`。`status` 为 `running`、`completed`、`failed` 或 `stopped`。`label` 是公开摘要，`durationMs` 可缺省。原始参数、工具输出和推理正文不属于操作摘要。
- `view=messages` 可直接读取每轮的 `activities` 数组，最多最近 32 项。图片专用页不返回此字段。旧代理、重放或无法确认归属的操作可能没有实时事件。

## 长任务与连接心跳

`GET /projects` 返回 `recovery: true` 时，新建和直发可传 `"recovery": true`。统一入口还要核对当前代理和助手的 `proxies[].recovery`。默认关闭，排队不支持。收到 `turn.accepted` 后，代理约每 15 秒发送一条心跳。按原会话 ID 和 Codex 的 `turnId` 或 DSH 的 `requestId` 匹配。心跳只表示代理还在等待，不能据此判断成功或重复提交。

```json
{"type":"turn.heartbeat","sessionId":"session-a","turnId":"turn-1"}
```

启用后，浏览器断线不取消已接受的原生任务。本机代理保留会话写入锁，原连接上的停止和审批能力随断开失效。无游标的 `GET /sessions/{id}/history?view=messages` 在任务仍由代理跟踪时返回顶层 `runningForMs`，值为自接受起经过的毫秒数，可为零。若任务在读取历史期间完成，本次响应仍可能带有该字段，下一次读取再确认最终结果。字段缺失时需按原生历史核对结果。代理重启会清除跟踪状态。

## 工具审批

`GET /projects` 的 `approvals: true` 表示支持审批，统一后端还需核对目标来源的 `proxies[].approvals`。仅新建首条消息和直接续聊可以在请求体传 `"approvals":true`。默认不开启。排队、历史读取和重放不能接管原发送者的审批。

收到 `turn.accepted` 后，原流可能返回 `approval.requested`。核对 `sessionId` 和当前 Codex 的 `turnId` 或 DSH 的 `requestId`。按纯文本展示 `approval` 内的 `title`、`cwd`、`reason`、`detail`。按 `timeoutSeconds` 倒计时，最长 90 秒。不要保存、记录或在 URL 中传递 `approvalToken`。

向 `POST /sessions/{id}/approval` 发送单个 JSON 对象，最多 4096 字节。使用原流给出的 64 位十六进制令牌，以及对应的轮次或请求标识。以下令牌仅作格式示例。

```json
{"approvalToken":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","turnId":"turn-a","decision":"decline"}
```

- `kind=command` 或 `file` 可选 `accept`（仅一次）或 `decline`。Codex 的 `kind=permissions` 且 `allowTurn=true` 只接受 `turn`（本轮）或 `decline`。客户端不能提交新命令、路径或权限。
- HTTP `202` 表示代理已接收决定。收到同一令牌的 `approval.resolved` 时关闭卡片。操作可能已被原生端取消，继续读取原流和最终结果。重复、过期、范围或归属不符返回 `409`。断线时不要自动重试。

## 停止生成

直接发送返回的 `turn.accepted` 可能包含临时 `stopToken`。在原流仍有效时，向 `POST /sessions/{id}/stop` 提交 JSON。使用原回执中的 `sessionId`，新建时使用刚创建的会话。请求体最多 4096 字节，包含 `stopToken` 和恰好一个标识，Codex 用 `turnId`，DSH 用 `requestId`。不要记录、持久化或跨页面共享停止令牌。

收到 HTTP 202 和 `accepted:true` 后继续等待原流的终态。Codex 对指定轮次执行 `turn/interrupt`。DSH 的 `session/cancel` 按会话生效，代理先核对活动轮次、消息、事件游标和队列。原生接口不提供按轮次原子取消。无法核实、重复请求或令牌已失效时可能返回 409。请求中断时查询原生历史，切勿自动重发或假定已停止。

## Codex 占用与排队

Codex 在 `thread/resume` 阶段明确报告目标会话已有写入方，或[共享服务模式](../guides/usage.md#让-codex-桌面端收到新会话通知)在提交前读到 `active` 状态时，纯文本 `/messages` 返回带 `code=active_writer` 的 HTTP `409`。此时消息尚未提交。共享模式在恢复前和恢复后检查状态。读到 `systemError` 时，会在同一连接查询最新一轮的状态。只有该轮有 ID 且确认为 `failed`，才允许继续当前手动发送，不会重发上一轮。若无法确认空闲则暂停直接发送。其他 `-32600` 错误和 `turn/start` 阶段的失败不会生成排队确认。下例的确认值只作示意。

```json
{"code":"active_writer","error":"…","requestId":"confirmation-a"}
```

1. 保留草稿。用户可以等原客户端释放会话后重新直接发送，也可以明确选择让原客户端排队处理。普通的 `409` 没有此选项。
2. 确认排队时，以 `application/json` 向同一进程的 `POST /sessions/{id}/queue` 提交原文和刚收到的确认值。

   ```json
   {"text":"继续检查分页测试","requestId":"confirmation-a"}
   ```

3. 代理要求 Codex 回执包含非空的队列项 ID，客户端消息 ID 与确认值一致，且输入只有一段与原文相同的文本。核对成功后返回 HTTP `202`，表示已入队。调用方应检查 `sessionId` 和 `requestId`，并保留 `queueId`。实际执行由原客户端负责。

   ```json
   {"sessionId":"session-a","requestId":"confirmation-a","queueId":"queue-a"}
   ```

4. 查原会话历史，用用户消息的 `clientId` 与上面的 `requestId` 对应，同时核对原文，再检查匹配轮次是否完成。`queueId` 只标识队列项。单凭正文相同无法判断是否送达。若历史暂时显示 `interrupted`，同时没有 `completedAt` 和 `error`，网页仍会等待原客户端写入结束记录。

每个会话最多保留一个确认，自代理生成起有效 5 分钟，绑定本次原文。新的直接发送会取代旧确认，代理重启也会清空确认。代理在调用 Codex 前消耗有效确认。响应丢失、超时或回执与输入不符时，请在原客户端核对，勿自动补发。

## DSH 重试与失败

| 现象 | 处理方式 |
| --- | --- |
| 断线、没有结束事件或 `turn.error` 缺少 `turnId` | 先查历史。结果未知时使用同一个会话 ID、`requestId` 和原文重试。已结束的请求会重放原结果。 |
| `turn.error` 有 `turnId` | 原轮次已结束，可能失败、中止或没有文字回复。核对后如需新一轮，换用新的请求 ID。 |
| `turn.error` 的 `errorCode` 为 `AUTH` 或 `INVALID_REQUEST` | 分别核对 DSH 模型凭据，或输入与模型设置。模型返回的错误不改变已开始的 HTTP 事件流状态码。 |
| `turn.error` 的 `message` 包含 `input-required` | DSH 正等待回答或审批。先到 DSH 处理，再核对原请求。这类事件没有已结束的 `turnId`。 |
| HTTP `409`，`error` 包含 `session/writer-held` | 等持有原会话的 DSH 进程释放写入权，再用原请求重试。需要切回桌面端时，先停止持有会话的测试代理。 |
| HTTP `400`，提示 `requestId already belongs to a different message` | 历史中已找到同 ID 的不同正文。重试请恢复原文，新提问请换 ID。 |

同一代理同一会话同时只允许一次写入，回环和局域网入口共享此限制。DSH 可以在另一个请求进行时按 ID 和原文取回已结束的旧结果。HTTP 客户端断线后，代理启动的 DSH Web Host 仍可能继续处理已接受的消息。若 Host 意外退出，代理会取消未完成请求并停止监听。重启后先核对历史。

## 常见状态码与等待时间

事件流开始前的应用错误通常以 JSON 的 `error` 字段返回。流开始后，按事件判断结果。

| HTTP 状态 | 常见原因 |
| --- | --- |
| `400` / `415` | 参数、正文、分页或请求 ID 无效，或未使用 JSON 媒体类型。 |
| `401` / `403` | 凭据无效或过期，或连接来源不符合局域网入口限制。 |
| `404` | 路由或项目 ID 不存在，或 DSH 返回会话不存在。Codex 原生调用的未知会话错误通常按 `502` 返回。 |
| `409` | 独立目录分配失败、项目目录被替换或不可用、会话忙、写入权被占用、排队确认不匹配、过期或已使用。 |
| `501` | 助手没有提供新建接口，或当前版本不支持排队。 |
| `502` / `504` | 助手调用失败、回执异常或等待超时。历史项目创建前核对失败见 [`history_check_failed`](#可选项目与新建会话)。读取子会话时，`502` 且 `code=subagent_unavailable` 表示缺少父会话 ID，或 DSH 无法核实子会话信息或父子关系。可在 DSH 中查看父会话。 |

代理写 JSON 响应或单条流事件时设置 15 秒写入期限。单次 Codex RPC 或 DSH Host HTTP 请求限时 30 秒。两个助手的直接发送总期限均为 2 小时。

网页首次连接时，确认或恢复登录、获取项目和会话列表、定位上次会话共用 60 秒。其中定位后续分页最多使用 12 秒，失败时可以先使用首页。此后每次读取列表或手动加载历史最多等待 60 秒。直接发送在接收确认前或未开启恢复时最多等待 5 分 30 秒。开启恢复并收到确认后，网页前台连续 60 秒未收到有效心跳会转为历史核对。回到前台时若心跳已滞后至少 30 秒，可再等 20 秒接收缓存事件。排队回执最多等待 30 秒。从点击确认起两分钟内，网页先核对最近 3 轮，必要时按游标补读到上次可见的位置。更早的记录可以手动翻页核对。停止跟踪不会撤回已提交的消息。

共享连接见 [Codex Unix 套接字](../../local-proxy/internal/codex/socket.go)。网页在前台用 `?limit=3&view=messages` 跟进已打开的会话，必要时沿游标补足未看到的轮次。网页直接发送成功后约 500 毫秒先核对一次精简历史。空闲约每 8 秒检查，未结束约每 3 秒检查，列表约每 24 秒更新。单次自动检查限时 20 秒，其中列表请求在直连时最多占 8 秒，在统一后端模式下连同项目和定位查询最多占 12 秒。失败后延长间隔至最多 60 秒。排队跟踪使用独立的两分钟时限。

- 网页实现见[请求与缓存](../../web/src/api/client.ts)、[流式事件](../../web/src/api/stream.ts)、[前台同步](../../web/src/features/sessions/sync.ts)和[工作区与排队跟踪](../../web/src/stores/workspace.ts)。
- 代理实现见[浏览器登录](../../local-proxy/internal/httpapi/browser.go)、[项目选择与新建](../../local-proxy/internal/httpapi/projects.go)、[工作目录分配和历史复核](../../local-proxy/internal/httpapi/workspaces.go)、[排队确认](../../local-proxy/internal/httpapi/queue.go)、[Codex 适配器](../../local-proxy/internal/codex/adapter.go)和 [DSH 发送逻辑](../../local-proxy/internal/dsh/send.go)。
