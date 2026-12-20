# SessionHub 网页与本机代理如何配合

[React 入口](../../web/src/main.tsx)挂载[应用路由](../../web/src/app/App.tsx)。[本机代理入口](../../local-proxy/cmd/sessionhub/main.go)把网页和会话 API 组合到一个 HTTP 服务。也可以由[统一后端入口](../../server/cmd/sessionhub-server/main.go)托管相同的静态资源。网页通过同源的 [`/api/v1` 接口](../reference/session-api.md)通信，网页组件无需知道 Codex、DSH 的程序路径或服务器的文件结构。

## 网页从哪里加载

| 场景 | 网页来源 | 请求去向 |
| --- | --- | --- |
| [单独开发](../guides/usage.md#单独开发网页) | [Vite](../../web/vite.config.ts) 提供 React 模块和热更新 | 浏览器请求当前来源的 `/api/v1/`。Vite 保留原始 Host 和 Origin，默认转给本机 3213 端口。 |
| [打包运行](../guides/usage.md#在浏览器中续聊) | [网页处理器](../../web/embed.go)提供编译时嵌入的入口和 `/web/` 下的静态文件 | 直连时由[本机代理](../../local-proxy/internal/httpapi/handler.go)处理 API 请求。通过统一入口访问时，由[后端网关](../../server/internal/gateway/gateway.go)聚合列表并转发会话请求。 |

Vite 的构建目录是 `web/static/dist/`，生成文件不进 Git。`SESSIONHUB_DEV_PORT` 只设置开发时的转发端口，不影响生产构建。没有构建产物时，Go 仍可编译，访问首页会看到构建提示。部署新版时要先构建前端，再编译 Go。对话组件按需加载，旧标签页如果找不到更新前的分块脚本，可以手动重新加载网页。

## Codex 和 DSH 图标

[AgentLogo](../../web/src/components/AgentLogo.tsx) 根据 `agent` 字段选择图标。回复头像、输入框工具栏、独立会话列表和新建独立会话的欢迎页共用这个组件。统一网页还在[来源筛选](../../web/src/components/layout/SourceFilter.tsx)和[助手选择框](../../web/src/features/projects/ProjectDialog.tsx)中显示图标。旁边的文字提供助手名称，图片使用空的 `alt`，避免读屏软件重复朗读。

| 助手 | 图标来源 | 主题切换 |
| --- | --- | --- |
| Codex | OpenAI 官方 VS Code 扩展中的[应用图标](../../web/src/assets/codex.png) | 浅色和深色模式均显示蓝紫色云朵。 |
| DSH | DeepSeek Harness 网页版的[鲸鱼图标](../../web/src/assets/dsh.svg) | 浅色模式使用黑色原图，深色模式通过 `dark:invert` 显示白色鲸鱼。 |

Vite 将两份图片打包为 `/web/assets/` 下带内容哈希的文件。浏览器从当前 SessionHub 服务加载图标，无需访问外部图床。原始资源的版本、出处和许可说明见 [NOTICE.txt](../../web/public/NOTICE.txt)，打包后可在 `/web/NOTICE.txt` 查看。替换图标时同步更新来源记录，再运行[图标回归](../testing/web-session-roundtrip.md#助手图标)。

## 从登录到打开会话

1. [应用路由](../../web/src/app/App.tsx)给示例和实际会话分配独立的工作区。`/#/examples` 只用[内置示例](../../web/src/features/projects/examples.ts)，不会恢复登录或请求会话数据。实际工作区与页面同寿命。切到示例时取消请求、清空私有查询缓存，保留内存中的草稿和回执，并继续监听退出通知。返回后先重新确认登录。
2. [登录流程](../../web/src/features/auth/login.ts)先通过 `/browser-session` 检查浏览器登录。统一网页根据[后端响应头](../reference/session-api.md#统一后端)显示网页令牌、长期邮件密钥或一次性登录码的输入提示。业务请求返回 `401` 导致登录失效时，统一网页会再次读取该接口，只更新登录提示，保留正在输入的内容。登录后浏览器携带 HttpOnly Cookie，列表加载失败时重试只重新读取数据。主动退出会清空当前工作区，并通过 BroadcastChannel 通知同源的其他标签页。
3. [数据读取](../../web/src/features/sessions/repository.ts)同时取得助手、预设项目和首页会话。[最近访问记录](../../web/src/features/sessions/catalog.ts)在直连时按助手保存原生 ID，在统一模式下单独保存最近的全局 ID，恢复时在代理返回的列表里定位。历史会话按原助手的列表展示。
4. [工作区](../../web/src/stores/workspace.ts)用 Zustand 管理选中项、请求状态和中断操作。[请求客户端](../../web/src/api/client.ts)用 TanStack Query 在内存中缓存项目、会话列表与各会话的历史。[草稿、重试标识和排队回执](../../web/src/features/chat/outbox.ts)只在当前页面有效。直连时即使会话和项目列表都为空，也可从 `assistants` 识别助手。助手发生变化会清空旧输入和回执，按新助手读取历史。

没有可恢复的会话时，网页优先选择首页中有内容、无需升级的普通会话。DSH 的[会话列表](../../local-proxy/internal/dsh/list.go)标记空白、只读子会话和待升级会话。[输入框](../../web/src/features/chat/Composer.tsx)和工作区都拦截向后两类会话发送消息。列表确认升级完成后，如果当前历史先前未能加载，工作区会重新读取一次。

DSH 的[历史首页](../../local-proxy/internal/dsh/history.go)能补充上次使用的模型。[工作区](../../web/src/stores/workspace.ts)按同一会话的 `modelSeq` 比较列表和历史中的模型记录。旧响应或缓存摘要不会覆盖已经确认的更新记录。供应商、模型和推理强度一起更新，避免沿用上个模型的强度。前台同步发现历史变化、最新一轮已结束且列表没有给出更新序号时，额外读取一次 `history?limit=1&view=messages&model=1`，最多等待 3 秒。这次读取只用于补全模型，不替换正文和分页游标。

## 两个新建入口

[全局新建](../../web/src/app/Dashboard.tsx)根据来源筛选可用助手。只有一个可用助手时直接建立页面草稿，否则[选择框](../../web/src/features/projects/ProjectDialog.tsx)按服务器展示助手并禁用离线项。兼容旧代理时，只有缺少整个 `assistants` 字段才会显示旧的项目选择框。

[侧栏](../../web/src/components/layout/Sidebar.tsx)将带 `independent` 的会话放在“独立会话”中，具体路径仅在[详情](../../web/src/features/sessions/Details.tsx)展示。项目会话按代理、助手和目录分组。[项目入口](../../web/src/features/sessions/catalog.ts)优先使用配置项，再从历史记录的 `historyProjectId` 补充“＋”。同一组的草稿和创建结果确认提示共用一个页面内标识。切换入口时保留它们，发送使用最新的项目 ID，浏览器不会把历史路径拼进新建请求。

[列表读取](../../web/src/features/sessions/repository.ts)在直连和统一模式下都重新获取可用项目。手动刷新列表或在同一页面重新登录时，已创建的会话按会话 ID 定位。项目草稿则按代理、助手和目录查找可用入口，必要时继续翻页。原来的 DSH 会话移动后，同一目录下的其他普通会话仍可提供入口。若入口失效，保留当前输入并暂停发送。翻页只读部分代理，其他代理的读取错误会保留到它们再次返回记录或从首页刷新。

[本机代理](../../local-proxy/internal/httpapi/workspaces.go)在首条消息到达后分配独立目录，或重新核对历史项目。新建完成前由[项目处理器](../../local-proxy/internal/httpapi/projects.go)比对目录身份。DSH 独立会话按最初的创建目录识别，普通历史项目的“＋”使用当前目录。配置和请求约定见[新建会话接口](../reference/session-api.md#可选项目与新建会话)。

## 发送与同步

- [图片输入](../../web/src/features/chat/useImageInput.ts)在浏览器内处理缩略图和压缩。[请求客户端](../../web/src/api/client.ts)分块发往[目标代理](../../local-proxy/internal/httpapi/images.go)，所有图片上传成功后才提交消息。切换图片会使原 DSH 重试标识失效。上传进度累加代理确认的 data URL 字节数。拒收的分块不计入进度，降级后从上一次确认的位置继续。最后一段上传完成后显示正在提交，直到收到助手的接收回执或回复。
- [停止回执](../../local-proxy/internal/httpapi/stop.go)只在原请求期间生效。按钮等待原生结果，关闭浏览器不等同于请求停止。

- [发送流程](../../web/src/features/chat/delivery.ts)由用户提交触发。首条消息按所选新建标识发送。`session.created` 必须确认来源、独立会话标记和非空目录，项目会话还要求目录与草稿一致。确认后切换到返回的会话 ID。[流式读取](../../web/src/api/stream.ts)按行解析 NDJSON，核对事件中的会话 ID、轮次 ID 和 DSH 请求 ID。标识冲突时停止读取，保留输入供用户核对。`turn.accepted` 返回的工作目录会立即反映在页面上。模型与推理强度只读展示。
- [回执核对](../../web/src/features/chat/outbox.ts)按当前会话查找匹配的用户消息。Codex 直发核对 `turnId` 和发送时的原文，编辑输入不会取消核对或解除重发限制。排队核对 `clientId` 和原文，点击入队时就将请求 ID 与即将过期的排队选项分开保存。DSH 保留原请求 ID 供原文重试。输入经过编辑后，即使改回原文，旧回执也不会清空新输入。新建结果未知时，清空输入或切换会话均保留项目的确认提示。
- [前台同步](../../web/src/features/sessions/sync.ts)负责轮询、暂停和退避。切换会话、发送或手动读取会取消旧的后台请求。自动更新只读历史和列表，不会重发消息。遇到 Codex 写入占用时，需要用户明确确认才能入队。网页收到排队选项后计时 5 分钟，返回前台或提交时也检查有效期。同源标签页在发起直发时通过 BroadcastChannel 通知会话 ID。收到通知的页面收起旧选项并忽略旧请求迟到的排队确认。最终有效性由[代理](../../local-proxy/internal/httpapi/queue.go)判断。
- 打开、翻页、刷新和轮询使用 `view=messages`。切换时按代理、助手、会话 ID 查找内存缓存，有记录就先显示并在后台核对，刷新期间阻止发送。刷新失败保留已有记录并提示错误，代理离线时禁止发送。退出登录时清空缓存。
- [消息组件](../../web/src/features/chat/Message.tsx)渲染到带图片标记的消息时，按原页游标和页长异步读取 `images=only`。同页共用请求，匹配时核对轮次、用户消息位置、回执标识和图片数。图片请求只影响预览，迟到的响应不能替换正文。未命中或失败时可单独重试。当前按页取图，同页其他图片也可能被下载。
- [历史合并](../../web/src/features/chat/timeline.ts)按轮次 ID 去重，更新分页重叠区内的旧轮次。Codex 直发和排队都记住提交前的最新历史轮次。核对回执时，网页沿游标补齐新消息，必要时查到待核对的消息或提交前的位置。若该轮被撤回，后续核对改用仍能读到的最近一条更早记录。没有更早记录时继续查到回执或历史末尾。
- Codex 暂缺结束记录时保留同轮已收全的回复，并同步后续轮次。对已排入历史的临时回复，每次同步最多额外读取一页 25 轮，只更新已显示的记录，保留原分页游标。未读到对应范围的检查不计入撤回判断。若两次核对间隔至少 8 秒且都确认该轮消失，才按撤回处理。明确的失败或中止会替换临时结果。DSH 重放当前轮时保留同轮中此前的问答，只有本次重放的回复显示“已完成”。

## 会话状态和操作进度

[侧栏状态](../../web/src/components/layout/runStatus.ts)优先使用本页的发送、停止和审批信号。后台行读取列表状态，不逐条请求历史。分页保留的旧行在刷新时清除过期状态。[操作记录](../../web/src/features/chat/ActivityLog.tsx)按本轮的操作 ID 合并开始和结束事件，计时只更新当前回复的计时组件。

[Codex](../../local-proxy/internal/codex/activity.go)按原生轮次和工具项标识生成稳定 ID。[DSH](../../local-proxy/internal/dsh/activity_poll.go)先核对提交回执，再按日志序号读取增量。游标有缺口或跨轮时重新核对，多条用户请求共用一轮时省略无法归属的实时进度。[HTTP 层](../../local-proxy/internal/httpapi/activity.go)精简已开启进度的 Codex 事件，防止完整工具输出随终态重复传输。

## 长任务断线恢复

[本机代理](../../local-proxy/internal/httpapi/recovery.go)将助手执行与 HTTP 写入分开。收到原生确认前，断线会取消调用。确认后，代理按会话保留开始时间和写入限制，原生执行可以继续。只有原 HTTP 请求写入事件、发送心跳并向网页提供停止权限。审批还受原连接的取消信号约束。

[前端计时器](../../web/src/features/chat/sendDeadline.ts)在收到匹配的确认后改为检测心跳。前台连续 60 秒未收到本轮心跳就转入历史核对。页面在后台超时，回到前台时会再等 20 秒，让缓冲的事件到达。[工作区](../../web/src/stores/workspace.ts)通过精简历史首页的 `runningForMs` 恢复耗时，前台约每 3 秒核对一次。恢复依赖代理内存和原生历史，无需持久化草稿、图片或控制令牌。

## 审批归属与撤销

[网页](../../web/src/api/approval.ts)只在当前直发流收到匹配的发送确认后展示[审批卡片](../../web/src/features/chat/ApprovalCard.tsx)。[本机代理](../../local-proxy/internal/httpapi/approval.go)在内存里为每个请求生成一次性令牌。[统一后端](../../server/internal/gateway/route.go)沿用会话路由转发决定。超时或撤销后，迟到的决定不能应用到下一张卡片。

[Codex](../../local-proxy/internal/codex/approval_stream.go)在共享连接上核对轮次和发起客户端，等待期间继续读取取消通知。[DSH](../../local-proxy/internal/dsh/approval.go)将 Web Host 事件与当前请求的原生日志、工具参数和待审批状态核对。停止时先撤销网页令牌，再调用原生取消，避免提前答复改变 DSH 的日志位置。

## 阅读和复制

- [对话视图](../../web/src/features/chat/Chat.tsx)在更新时比较当前滚动位置和更新前的底部位置。读者停留在底部附近时跟随新回复。[虚拟滚动](../../web/src/features/chat/useTurnWindow.ts)在超过 20 轮时动态测量高度，保留视口中的轮次并向上下各多渲染 4 轮，在加载旧页和图片时用可见轮次的位置修正滚动。当前标签页在内存中最多记住 50 个会话的阅读位置。切回会话时，若目标轮次仍在缓存中，就恢复原位置。刷新页面会清除这些位置。
- [消息组件](../../web/src/features/chat/Message.tsx)以纯文本展示正在接收的回复。流式接收结束后和读取历史时，助手消息使用 [Markdown 渲染](../../web/src/features/chat/Markdown.tsx)。解析表格前先处理[公式和行内代码](../../web/src/features/chat/literals.ts)。原始 HTML 中的公式恢复为源码，引用式链接和图片的地址定义在原位置保留。复制代码时使用解析后的代码块内容，去除引用或列表前缀并保留代码本身的缩进。复制整条回复时保留原始 Markdown。

## 文件卡片与预览

- [代理](../../local-proxy/internal/httpapi/output.go)只在精简历史里为助手提到的文件签发 ID。它先核对会话与目录，再按[路径规则](../../local-proxy/internal/httpapi/output_paths.go)过滤候选项。直接发送成功后，网页将下一次前台历史检查提前至约 500 毫秒，等原生记录确认后展示卡片。
- [正文链接](../../web/src/features/chat/Markdown.tsx)用[同一轮文件的目标地址](../../web/src/api/outputFiles.ts)匹配 Markdown 链接。匹配时去掉片段、解码一次并移除开头的 `./`。只有唯一匹配才调用文件卡片的预览方法。未匹配的链接保留原文。预览中的 Markdown 没有会话文件映射，里面的链接不会打开其他文件。
- [文件卡片](../../web/src/features/chat/OutputDocuments.tsx)只持有元数据。打开时，[客户端](../../web/src/api/outputFiles.ts)核对返回的会话、文件信息和字节数。切换会话或关闭预览会取消未完成的请求。统一模式由[网关](../../server/internal/gateway/files.go)核对来源返回的会话和文件 ID，改写会话 ID 后交给网页。
- Markdown 复用消息渲染器。[代码预览](../../web/src/features/chat/CodeOutput.tsx)分段显示大文件。[PDF 预览](../../web/src/features/chat/PdfOutput.tsx)从本地静态资源按需加载 PDF.js，逐页绘制到画布。下载使用原始字节，无需向第三方服务传送文件。

## 统一后端的会话定位

[后端](../../server/internal/gateway/gateway.go)在列表中增加 `proxies`。网页根据这个字段识别统一模式，空数组表示没有配置代理。侧栏用代理 ID、助手和工作目录分组。会话 ID 和项目 ID 由服务端分别编码，内含稳定代理 ID、助手、资源类型及原生 ID。网页用返回的 ID 路由请求和隔离输入、查询缓存及排队回执。来源切换或首页排序变化时保留已选会话，原生 ID 用于搜索和详情展示。

[本机代理](../../local-proxy/internal/relay/client.go)主动建立 WebSocket 连接。[后端连接池](../../server/internal/relay/hub.go)按代理 ID 和助手找到连接，用连接内的请求 ID 区分并发读取、发送和取消操作。代理的直连与转发共用[业务处理器](../../local-proxy/internal/httpapi/handler.go)，同一原生会话共用写入限制和排队确认。浏览器凭据各自验证，不通过 WebSocket 传递。

[列表聚合](../../server/internal/gateway/catalog.go)按页并发读取各来源，单个来源失败时返回其余结果。统一模式下网页在刷新和翻页时同时更新可新建项目和在线状态。如果已选会话所在的来源恢复，下一次刷新首页时会按需要继续翻页定位。重开网页遇到部分来源不可用时，临时显示的其他会话不会覆盖最近位置。[消息路由](../../server/internal/gateway/route.go)仅发送到所选来源，核对历史、排队回执和流事件的原生会话 ID，并在交给网页前改为全局 ID。新建时从首个 `session.created` 起固定目标。中途断线不补发完成事件，按已有的送达核对流程处理。

配置与接口见[统一后端](../reference/session-api.md#统一后端)。自动回归入口见[网页与局域网验收](../testing/web-session-roundtrip.md#浏览器)。
