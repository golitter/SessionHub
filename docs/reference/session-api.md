# SessionHub 会话 HTTP 接口

基础路径为 `/api/v1`。每个代理进程只服务一个助手，默认使用 Codex。不同进程的会话、登录码和排队确认各自独立。启动方法见 [README](../../README.md#启动本地-http-接口)。

## 登录与连接

网页首页和静态资源可直接打开，未连接时展示内置示例。读取或写入会话时，在请求头传 `Authorization: Bearer TOKEN`，其中 `TOKEN` 为该进程的主令牌或兑换到的临时令牌。令牌不放在 URL 中。代理使用 HTTP，局域网访问仅适用于可信网络。

| 方法与路径 | 请求 | 成功结果 |
| --- | --- | --- |
| `POST /mail-login` | 用邮件登录码作为 Bearer 值，无需正文 | HTTP `200`，JSON 的 `token` 字段是临时令牌 |
| `DELETE /mail-login` | 用上一步的临时令牌作为 Bearer 值 | HTTP `204`，无正文，临时登录失效 |

登录码从启动起 10 分钟内只能用一次，临时令牌自兑换起有效 1 小时。未启用邮件、登录码无效、过期或已使用时，用该码兑换会返回 `401`。凭据只用于本次代理进程。详情见[启动邮件配置](../../local-proxy/docs/startup-mail.md)。

## 列表与历史

| 请求 | 参数 | 返回字段 |
| --- | --- | --- |
| `GET /sessions` | 可选 `cwd`、`limit`、`cursor` | `sessions`、`nextCursor` |
| `GET /sessions/{id}/history` | 可选 `limit`、`cursor` | `sessionId`、`turns`、`nextCursor` |

从列表取原生 `id`，编码为一个 URL 路径段。不要用标题或目录作 ID。`cwd` 按代理所在电脑的工作目录筛选，建议使用绝对路径。`limit` 默认为 25，必须是正整数。翻页时保持筛选条件不变，将上页的 `nextCursor` 原样作为查询参数值进行 URL 编码。返回 `null` 表示已到末页。

列表项格式如下。时间戳 `updatedAt` 的单位是秒。DSH 切换工作目录后，`cwd` 是当前目录，`originalCwd` 表示不同的创建目录。

```json
{
  "sessions": [
    {
      "id": "session-a",
      "agent": "dsh",
      "title": "验证分页",
      "cwd": "/work/demo/src",
      "originalCwd": "/work/demo",
      "modelProvider": "example",
      "updatedAt": 1720000000
    }
  ],
  "nextCursor": null
}
```

`turns` 从新到旧排列，每轮内的 `items` 按原顺序排列。按时间正序展示时，只需反转轮次，较早的分页放在已有内容前面。Codex 返回原始轮次，DSH 将文本整理为 `userMessage` 和 `agentMessage`，省略工具、系统提示和附件。客户端应核对返回的 `sessionId`。

## 直接发送

`POST /sessions/{id}/messages` 要求 `Content-Type: application/json`。正文须为单个 JSON 对象，大小上限为 1 MiB，`text` 不能全是空白。以下请求会向原会话追加消息，可能消耗模型额度。

```json
{"text":"继续检查分页测试"}
```

DSH 可额外提供 `requestId`，建议在发送前为每条新消息生成一个唯一值，便于在回执丢失时重试。省略时由代理生成。显式提供时必须是 1 到 128 字节的字符串，不含首尾空白或换行。Codex 的直接发送不接受此字段。

```json
{"text":"继续检查分页测试","requestId":"followup-001"}
```

代理开始返回事件时，HTTP 状态为 `200`，类型为 `application/x-ndjson`。按换行解析 JSON，网络数据块可能从一个字符或一行中间分开。下例省略了非必要字段。

```jsonl
{"type":"turn.accepted","sessionId":"session-a","requestId":"followup-001","cwd":"/work/demo/src"}
{"type":"dsh.event","method":"item/completed","params":{"threadId":"session-a","turnId":"dsh-5","item":{"type":"agentMessage","text":"检查完成"}}}
{"type":"dsh.event","method":"turn/completed","params":{"threadId":"session-a","turn":{"id":"dsh-5","status":"completed"}}}
```

| 信号 | 客户端处理 |
| --- | --- |
| `type=turn.accepted` | 记录原会话 ID、目录以及可用的请求 ID 或轮次 ID，继续等待。 |
| `method=item/agentMessage/delta` | 将 Codex 的 `params.delta` 追加到当前回复片段。 |
| `method=item/completed` | 对 `agentMessage` 使用完整正文替换同一项的增量，避免重复显示。DSH 按完整消息返回。 |
| `method=turn/completed` | 核对目标轮次和 `params.turn.status`。只有 `completed` 表示本轮成功结束。 |
| `type=turn.error` | 读取 `message`，结合可用的 `requestId`、`turnId` 和 `errorCode` 判断下一步。 |

收到完整的结束事件后，即使连接在响应收尾时断开，也应以该事件为准。若没有结束事件，先查询历史。自动重发可能导致原会话重复写入。

## Codex 占用与排队

仅当恢复目标会话时明确报告另一端持有写入权，`/messages` 才会返回带 `code=active_writer` 的 HTTP `409`。下例的确认值只作示意。

```json
{"code":"active_writer","error":"…","requestId":"confirmation-a"}
```

1. 保留草稿。用户可以等原客户端释放会话后重新直接发送，也可以明确选择让原客户端排队处理。普通的 `409` 没有此选项。
2. 确认排队时，以 `application/json` 向同一进程的 `POST /sessions/{id}/queue` 提交原文和刚收到的确认值。

   ```json
   {"text":"继续检查分页测试","requestId":"confirmation-a"}
   ```

3. HTTP `202` 表示已入队。核对 `sessionId` 和 `requestId`，并保留 `queueId`。实际执行由原客户端负责。

   ```json
   {"sessionId":"session-a","requestId":"confirmation-a","queueId":"queue-a"}
   ```

4. 查原会话历史，用用户消息的 `clientId` 与上面的 `requestId` 对应，同时核对原文，再检查匹配轮次是否完成。`queueId` 只标识队列项。单凭正文相同无法判断是否送达。

每个会话最多保留一个确认，有效期 5 分钟，仅绑定本次原文。新的直接发送会取代旧确认，代理重启也会清空确认。代理在调用 Codex 前消耗有效确认。响应丢失、超时或回执与输入不符时，请在原客户端核对，勿自动补发。

## DSH 重试与失败

| 现象 | 处理方式 |
| --- | --- |
| 断线、没有结束事件或 `turn.error` 缺少 `turnId` | 先查历史。结果未知时使用同一个会话 ID、`requestId` 和原文重试。已结束的请求会重放原结果。 |
| `turn.error` 有 `turnId` | 原轮次已结束，可能失败、中止或没有文字回复。核对后如需新一轮，换用新的请求 ID。 |
| `AUTH`、`INVALID_REQUEST`、`input-required` | 分别核对 DSH 模型凭据、输入与模型设置，或回到 DSH 回答问题和处理审批。 |
| `session/writer-held` | 等持有原会话的 DSH 进程释放写入权，再用原请求重试。需要切回桌面端时，先停止持有会话的测试代理。 |

同一代理同一会话同时只允许一次写入，回环和局域网入口共享此限制。DSH 可以在另一个请求进行时取回已完成的旧结果。Host 意外退出会使代理取消未完成请求并停止监听。重启后先核对历史。

## 常见状态码与等待时间

事件流开始前的应用错误通常以 JSON 的 `error` 字段返回。流开始后，按事件判断结果。

| HTTP 状态 | 常见原因 |
| --- | --- |
| `400` / `415` | 参数、正文、分页或请求 ID 无效，或未使用 JSON 媒体类型。 |
| `401` / `403` | 凭据无效或过期，或连接来源不符合局域网入口限制。 |
| `404` | 路由不存在，或助手明确报告找不到会话。 |
| `409` | 会话忙、写入权被占用、排队确认不匹配、过期或已使用。 |
| `501` | 助手或当前 Codex 版本没有提供所需的排队接口。 |
| `502` / `504` | 助手调用失败、回执异常或等待超时。 |

代理对单次 HTTP 写入设置 15 秒期限。两个助手为直接发送设置 5 分钟期限。内嵌网页等待列表或历史最多 60 秒，等待直接发送最多 5 分 30 秒，等待排队回执最多 30 秒。排队后的自动核对从点击确认起计时两分钟。停止跟踪不会撤回已提交的消息。

相关实现见 [HTTP 处理](../../local-proxy/internal/httpapi/handler.go)、[排队确认](../../local-proxy/internal/httpapi/queue.go)、[Codex 适配器](../../local-proxy/internal/codex/adapter.go)和 [DSH 发送逻辑](../../local-proxy/internal/dsh/send.go)。
