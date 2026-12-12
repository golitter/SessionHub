# SessionHub 网页与本机代理如何配合

[React 入口](../../web/src/main.tsx)挂载[应用路由](../../web/src/app/App.tsx)。[本机代理入口](../../local-proxy/cmd/sessionhub/main.go)把网页和会话 API 组合到一个 HTTP 服务。两者通过同源的 [`/api/v1` 接口](../reference/session-api.md)通信，网页组件无需知道 Codex、DSH 的程序路径或服务器的文件结构。

## 网页从哪里加载

| 场景 | 网页来源 | 请求去向 |
| --- | --- | --- |
| [单独开发](../../README.md#单独开发网页) | [Vite](../../web/vite.config.ts) 提供 React 模块和热更新 | 浏览器请求当前来源的 `/api/v1/`。Vite 保留原始 Host 和 Origin，默认转给本机 3213 端口。 |
| [打包运行](../../README.md#在浏览器中续聊) | [网页处理器](../../web/embed.go)提供编译时嵌入的入口和 `/web/` 下的静态文件 | 同一个监听地址将 API 请求交给 [Go 处理器](../../local-proxy/internal/httpapi/handler.go)。启用局域网访问时，两个入口共用同一组处理器。 |

Vite 的构建目录是 `web/static/dist/`，生成文件不进 Git。`SESSIONHUB_DEV_PORT` 只设置开发时的转发端口，不影响生产构建。没有构建产物时，Go 仍可编译，访问首页会看到构建提示。部署新版时要先构建前端，再编译 Go。对话组件按需加载，旧标签页如果找不到更新前的分块脚本，可以手动重新加载网页。

## 从登录到打开会话

1. [应用路由](../../web/src/app/App.tsx)给示例和实际会话分配独立的工作区。`/#/examples` 只用[内置示例](../../web/src/features/projects/examples.ts)，不会恢复登录或请求会话数据。
2. [登录流程](../../web/src/features/auth/login.ts)先检查浏览器的 HttpOnly Cookie。需要登录时才提交令牌或邮件登录码。登录成功后列表加载失败，重试只重新读取数据。主动退出会清空当前工作区，并通过 BroadcastChannel 通知同源的其他标签页。
3. [数据读取](../../web/src/features/sessions/repository.ts)同时取得项目和首页会话。[最近访问记录](../../web/src/features/sessions/catalog.ts)只存按助手区分的原生 ID，恢复时在代理返回的列表里定位。项目清单只限定新建范围，历史会话按原助手的列表展示。
4. [工作区](../../web/src/stores/workspace.ts)用 Zustand 管理选中项、请求状态和中断操作。[请求客户端](../../web/src/api/client.ts)用 TanStack Query 在内存中缓存项目、会话列表与各会话的历史。[草稿、重试标识和排队回执](../../web/src/features/chat/outbox.ts)只在当前页面有效。如果重新登录时项目和会话列表都为空，等会话出现后再核对助手。助手发生变化时清空旧输入和回执，按新助手读取历史。

## 发送与同步

- [发送流程](../../web/src/features/chat/delivery.ts)由用户提交触发。新建会话先提交预设项目 ID 和首条消息，收到 `session.created` 后切换到原生会话 ID。[流式读取](../../web/src/api/stream.ts)按行解析 NDJSON，核对事件中的会话 ID、轮次 ID 和 DSH 请求 ID。标识冲突时停止读取，保留输入供用户核对。`turn.accepted` 返回的工作目录会立即反映在页面上。模型与推理强度只读展示。
- [回执核对](../../web/src/features/chat/outbox.ts)按当前会话查找匹配的用户消息。Codex 直发核对 `turnId` 和发送时的原文，编辑输入不会取消核对或解除重发限制。排队核对 `clientId` 和原文，点击入队时就将请求 ID 与即将过期的排队选项分开保存。DSH 保留原请求 ID 供原文重试。输入经过编辑后，即使改回原文，旧回执也不会清空新输入。新建结果未知时，清空输入或切换会话均保留项目的确认提示。
- [前台同步](../../web/src/features/sessions/sync.ts)负责轮询、暂停和退避。切换会话、发送或手动读取会取消旧的后台请求。自动更新只读历史和列表，不会重发消息。遇到 Codex 写入占用时，需要用户明确确认才能入队。网页收到排队选项后计时 5 分钟，返回前台或提交时也检查有效期。同源标签页在发起直发时通过 BroadcastChannel 通知会话 ID。收到通知的页面收起旧选项并忽略旧请求迟到的排队确认。最终有效性由[代理](../../local-proxy/internal/httpapi/queue.go)判断。
- [历史合并](../../web/src/features/chat/timeline.ts)按轮次 ID 去重，更新分页重叠区内的旧轮次。Codex 直发和排队都记住提交前的最新历史轮次。核对回执时，网页沿游标补齐新消息，必要时查到待核对的消息或提交前的位置。若该轮被撤回，后续核对改用仍能读到的最近一条更早记录。没有更早记录时继续查到回执或历史末尾。
- Codex 暂缺结束记录时保留同轮已收全的回复，并同步后续轮次。对已排入历史的临时回复，每次同步最多额外读取一页 25 轮，只更新已显示的记录，保留原分页游标。未读到对应范围的检查不计入撤回判断。若两次核对间隔至少 8 秒且都确认该轮消失，才按撤回处理。明确的失败或中止会替换临时结果。DSH 重放当前轮时保留同轮中此前的问答，只有本次重放的回复显示“已完成”。

## 阅读和复制

- [对话视图](../../web/src/features/chat/Chat.tsx)在更新时比较当前滚动位置和更新前的底部位置。读者停留在底部附近时跟随新回复。加载旧消息时，用新增的高度调整当下的滚动位置，保留等待期间的滚动。
- [消息组件](../../web/src/features/chat/Message.tsx)以纯文本展示正在接收的回复。流式接收结束后和读取历史时，助手消息使用 [Markdown 渲染](../../web/src/features/chat/Markdown.tsx)。解析表格前先处理[公式和行内代码](../../web/src/features/chat/literals.ts)。原始 HTML 中的公式恢复为源码，引用式链接和图片的地址定义在原位置保留。复制代码时使用解析后的代码块内容，去除引用或列表前缀并保留代码本身的缩进。复制整条回复时保留原始 Markdown。

## 接入范围

目前一个网页工作区连接一个本机代理，每个代理服务一个助手。[统一管理多台代理的后端](../TODOs.md)仍在规划中。接入时需要按代理区分请求目标、缓存、最近访问记录和草稿，尤其要覆盖两台代理返回相同会话 ID 的情况。现有测试入口见[网页与局域网验收](../testing/web-session-roundtrip.md#浏览器)。
