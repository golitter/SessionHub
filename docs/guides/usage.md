# SessionHub 使用与部署指南

[返回首页](../../README.md)

[在浏览器中续聊](#在浏览器中续聊) · [从一个网页连接多台代理](#从一个网页连接多台代理) · [在可信局域网中访问](#在可信局域网中访问) · [启动时发送登录邮件](#启动时发送登录邮件) · [试用本地 Codex 原型](#试用本地-codex-原型) · [试用本地 DSH 代理](#试用本地-dsh-代理) · [启动本地 HTTP 接口](#启动本地-http-接口) · [单独开发网页](#单独开发网页) · [网页回归测试](#网页回归测试) · [Windows 验收](#windows-验收)

## 在浏览器中续聊

如果已有打包了网页的可执行文件，运行 `sessionhub serve` 即可，网页运行时无需 Node.js。已配置[启动邮件](#启动时发送登录邮件)时，启动代理会尝试发信。临时测试可设置环境变量 `SESSIONHUB_MAIL_CONFIG=off`。

从源码运行需要 Go 1.22 或以上版本、Node.js 24 或以上版本和 pnpm 11。在仓库根目录先构建网页，再启动代理。示例中的 `-project .` 让当前仓库即使还没有会话也会出现在侧栏。

```sh
pnpm --dir web install --frozen-lockfile
pnpm --dir web build
go run ./local-proxy/cmd/sessionhub serve -project .
```

Go 编译时会嵌入 `web/static/dist/` 下的产物。修改前端后需重新构建网页并重新编译或运行 Go 程序。未构建网页时，首页会提示构建步骤，命令行和 HTTP 接口仍可用。开发时也可[单独启动前端](#单独开发网页)。

1. 在同一台电脑上打开 [SessionHub](http://127.0.0.1:3210/)。首次打开会看到独立登录页。点“浏览示例”可预览只读对话，点“返回登录”回到登录页。默认使用 Codex，首次读取会话时才会调用 `codex`。使用 DSH 时，在启动命令末尾加 `-agent dsh`，代理会先启动 DSH Web Host。若对应的 CLI 不在 `PATH` 上，用 `-codex` 或 `-dsh` 指定程序路径。
2. 复制终端中 `SessionHub bearer token` 后面的值，粘贴到登录页的“访问令牌或邮件登录码”框，点击“连接本机”。设置了非空的 `SESSIONHUB_TOKEN` 时，终端不会打印令牌，请输入自己设置的值。也可以输入本次启动邮件中的一次性登录码。
3. 点**“新建会话”**开始独立会话，或点**项目名右侧的“＋”**在原目录另开会话。两种操作都只打开草稿，发送第一条消息时才创建会话。要续聊旧会话，直接点击它的标题。
4. 侧栏集中显示独立会话，项目会话按目录分组。手机上点左上角“打开会话列表”。按 `Ctrl + K` 或 `⌘ + K` 可按标题、项目目录、会话 ID 或助手名搜索已加载的列表。搜索范围不含历史正文。点“加载更多会话”继续翻页。
5. 选中已有会话后，点右上角“会话详情”核对原生 ID 和目录。历史默认取最近 25 轮，大图较多时可能更少。网页先显示文字，再加载图片。图片暂时不可用时可点“重新加载图片”。在当前标签页切回有缓存的会话时，会先看到已有记录。后台刷新期间可以编辑输入，刷新结束后才能发送。向上滚动到顶部附近会自动加载上一页，也可点“加载更早的消息”。在长会话里只渲染视口附近的轮次，点“回到底部”可重新跟随回复。浏览器的页内查找只能匹配当前已渲染的内容。
6. 按 `Enter` 发送，`Shift + Enter` 换行。**发送会写入所选会话，可能消耗模型额度。** Codex 逐段显示回复，DSH 等待完整消息。直接发送时如出现“需要审批”，先滚动查看完整操作，再决定是否允许。

登录后，网页从当前会话或直连代理识别助手，在浏览器标签页显示 Codex 或 DSH。选中会话后，输入框左下角显示模型和推理强度，点“会话详情”可核对完整标识和供应商。Codex 显示当前或最近保存的配置，缺失的值显示为未知。DSH 只显示上次使用且有记录的值，下一轮可能不同。新建会话发送首条消息前没有模型信息。网页不提供模型或推理强度切换。

助手回复支持常用 Markdown 标题、加粗、列表、引用、表格、行内代码和代码块。宽表格可横向滚动。公式使用随代理打包的 [Temml](../../web/src/features/chat/Equation.tsx) 在本机生成 MathML，支持 `$…$`、`$$…$$`、`\(…\)` 和 `\[…\]`。外链和 HTML 保留原文，不加载外部图片。超长或无法识别的内容会退回文本显示。点“复制回复”可复制原始 Markdown。

### 在网页上确认工具操作

- 网页新建的 Codex 会话请求工作区可写、按需审批。续聊沿用原生会话策略。原生端未发出审批时，网页不会额外弹窗。SessionHub 不会自行开启 Codex 的实验性权限工具。
- DSH 使用原生会话的 `workspace-write` 或 `read-only` 预设。无法确认预设时，先在 DSH 核对权限再发送。
- 审批卡片会显示工作目录、申请原因和具体操作。核对命令、路径、文件改动和授权范围。有疑问就点“拒绝”。DSH 支持审批 bash、pwsh、write 和 edit 的沙箱权限请求。单次操作也可能申请解除文件沙箱限制。
- “允许一次”仅同意当前命令或文件操作。Codex 单独申请额外权限时只能选“本轮允许”或“拒绝”，本轮后续操作可能继续使用这些权限。网页不提供永久授权。
- 审批最多等待 90 秒。超时、断线或停止时不会自动授权。刷新后无法找回审批卡片，先核对原生会话结果。Codex 排队消息的审批由原客户端处理。

### 查看助手回复中的文件

在独立会话或[已配置的项目](#配置可新建会话的项目)里，试着请 Codex 或 DSH 生成一份报告。

> 请把本次测试结果保存到当前目录的 report.md，并在回复里给我一个指向它的 Markdown 链接。

等回复写入历史后，点消息下方的文件名预览，或点卡片右侧的下载图标。电脑上预览区在右侧，手机上全屏打开。Markdown 可切换渲染结果和源码，PDF 可翻页和缩放，代码可查看行号和复制。下载保存的是文件原件。预览期间若同步发现文件已更新或不可用，网页会提示并禁用旧文件的下载按钮。关闭预览后点“刷新对话”，再打开更新后的卡片。

复杂或超长的 Markdown 会直接显示原文，长代码按段阅读。加密 PDF 或需要特殊字体的 PDF 可能无法完整预览，可以下载后用本机阅读器打开。

没有卡片时，先点“刷新对话”，再核对以下条件。

- 助手在回复里写出了文件路径，例如指向 `report.md` 的 Markdown 链接或 `./docs/report.md`。仅在工具日志或用户提问里出现的文件不会展示。
- 文件位于该会话允许访问的工作目录内。仅在侧栏看到历史项目并不代表授权读取文件。网页不能浏览服务器目录或直接打开任意本机路径。
- 每轮最多显示 8 个文件，单个文件不超过 10 MiB。文本类文件要求 UTF-8 编码。隐藏路径、敏感文件名和符号链接等会被排除。

文件卡片指向工作目录的文件，历史里没有保存副本。助手也可能引用原本就在项目里的文件。请只配置愿意让网页登录者读取的项目，敏感信息不要放入可分享的报告。这里的预览和下载不需要上传文件，输入框仍只接受文字和图片。

### 发送图片和停止生成

输入框左下角的“＋”可选择图片或调用设备相机，也可以粘贴截图、拖入图片。发送前点缩略图可放大，点移除按钮可删除。只选图不输入文字时会附上“请查看图片。”。首条消息和续聊都支持发图，图片能否被模型理解取决于原生助手及模型。图片消息暂不支持 Codex 排队。

- 发送时可查看当前图片序号、已确认的上传量和总进度。上传量按编码后的图片计算，可能大于文件大小。出现“图片上传完成，正在提交…”时，助手尚未确认接收消息。
- 支持 JPEG、PNG 和 WebP，每条最多 4 张。单张原图最多 20 MiB，过大的图片会在浏览器尝试压缩。实际上传每张最多 2 MiB，合计最多 4 MiB。
- 图片随消息交给所选助手，可能保存在原生历史中。未发送的图片仅在当前页面保留，刷新就会丢失。历史中的外部链接、本机路径和无法读取的图片不会自动加载。
- 当前页面直接发起的任务收到可停止回执后，发送按钮变为“停止生成”。点击一次后等待原生结果。已执行的操作不会撤销。若另一端正在执行任务、归属不清或请求仍在排队，代理可能拒绝停止。刷新页面后无法继续使用上次的停止按钮。DSH 只能按会话取消，等待停止结果时请避免在其他客户端向同一会话发送新任务。

#### 发图或打开会话时感觉慢

| 看到的状态 | 怎么判断和处理 |
| --- | --- |
| 正在上传图片 | 进度按代理已确认的分块更新。等待回执时百分比会停留，单看它无法判断网速。若提示“图片上传失败，消息尚未发送”，可保留原文和图片重试。 |
| 图片上传完成，正在提交… | 所有图片都已上传，网页正在等消息回执。若断线后发送结果不明，先点“刷新对话”核对历史，避免重复发送。 |
| 已接受 | 已收到消息回执，正在等第一段回复。此时无需重新上传或再次发送。 |
| 打开历史时文字已显示，图片仍在加载 | 文字和图片分开读取。可以先读文字，出现“重新加载图片”时单独重试图片，无需重发消息。 |

在同一标签页切回会话可以复用已加载的记录。刷新网页后只恢复会话选择，历史要重新读取。要比较两种情况下的等待时间，可按[手机图片与会话切换](../testing/web-session-roundtrip.md#手机图片与会话切换)分别记录。

### 独立会话和项目会话

| 入口 | 适用场景 | 首次发送时使用的目录 |
| --- | --- | --- |
| 新建会话 | 临时提问、尝试新任务 | 所选机器上运行代理的用户主目录下，Codex 用 `~/.sessionhub/codex/`，DSH 用 `~/.sessionhub/dsh/`。每条新会话各建一个 `YYYYMMDD-随机ID` 子目录。 |
| 项目旁的“＋” | 在同一项目另起话题 | 沿用该项目的机器、助手和工作目录。原会话的消息不变。 |

统一网页按服务器列出助手，使用当前的来源筛选。只有一个可用助手时直接打开草稿，离线助手不可选。独立会话的具体目录可在“会话详情”查看。续聊沿用原生会话。DSH 更改工作目录后，详情可显示当前目录和创建目录，独立会话仍按创建目录归类。

历史项目无需预先配置。代理会核对普通历史会话及其目录。目录不可用，或项目中仅有只读子会话或待升级会话时，历史项目的“＋”会禁用。网页不提供目录浏览或路径输入。**独立目录只决定起始位置，助手的文件访问权限仍取决于原应用。** SessionHub 不自动清理这些目录，创建中断也可能留下目录。

### 配置可新建会话的项目

常用项目可写入用户配置目录下的 `sessionhub/projects.json`。Linux 默认是 `~/.config/sessionhub/projects.json`（设置了 `XDG_CONFIG_HOME` 时以它为准），macOS 是 `~/Library/Application Support/sessionhub/projects.json`，Windows 是 `%AppData%\sessionhub\projects.json`。文件内容示例如下，请换成存在的项目目录。

```json
{
  "projects": ["/work/SessionHub", "/work/research01"]
}
```

保存后在仓库根目录运行 `go run ./local-proxy/cmd/sessionhub serve` 就会按顺序加载这些项目。也可用 `-projects FILE` 指定另一份配置，或重复使用 `-project DIR` 临时指定项目。两种参数互斥，都会完全替代默认列表。下面的示例允许从当前仓库和 `local-proxy` 子目录中选择。

```sh
go run ./local-proxy/cmd/sessionhub serve -project . -project ./local-proxy
```

- 配置用于补充侧栏快捷入口，包括没有历史的项目。未提供配置或使用 `{"projects":[]}` 时，仍可新建独立会话、使用历史项目的“＋”和续聊。历史可见范围由原助手决定。
- `~/.sessionhub` 及其子目录保留给独立会话。将它们配置为普通项目会导致启动失败。Windows 上的 `~` 指代理运行用户的主目录。
- 配置内的相对路径从配置文件所在目录解析，命令行上的相对路径从启动目录解析。显式指定的文件缺失、配置格式有误、目录无效或重复都会导致启动失败。调整列表后需重启代理。预设目录被移走或替换时，代理会拒绝新建。刷新会话列表后，失效的快捷入口会消失，已有历史仍可查看。将原目录移回后再刷新即可恢复入口。
- 每个来源的独立会话和各个项目分别在当前页面暂存一份草稿。同一服务器、同一助手、同一目录的预设项目和历史项目共用一份草稿。重新加载网页或关闭标签页会丢失草稿。
- 收到新会话 ID 后，后续消息都写入这条会话。若提示“尚未创建会话”，刷新会话列表后可重试。若创建结果未知，网页会暂停该入口的新建操作，清空输入或切换会话也会保留提示。请先刷新会话列表，找到了就打开原会话。确认需要重试时，点“允许重新创建”恢复发送。该按钮本身不会发出消息。

### 保持登录和草稿

在同一浏览器打开同一地址，刷新、开新标签或关闭后重开都能恢复有效登录。主令牌或长期网页密钥登录有效 **7 天**，一次性登录码登录有效 **1 小时**。网页用 HttpOnly Cookie 保存独立的登录凭据，主令牌和长期密钥不会写入浏览器本地存储或网址。换设备、换地址或端口、清除 Cookie、登录到期或提供网页的服务重启后需要重新登录。首次加载列表失败时可点“重试加载”。

同一网址下，直连网页按助手记住最近打开的原生会话 ID，统一后端网页只记住最近打开的一个全局会话 ID。刷新或重开后，登录成功会自动在列表中找回该会话，包括在后续分页中的会话。如果会话已不可见或浏览器禁用了本地存储，Codex 打开首页第一条，DSH 优先打开[有内容且无需升级的普通会话](#试用本地-dsh-代理)。统一网页遇到部分来源离线时，临时显示的会话不会覆盖之前的位置。若查找过程中后续分页超时或出错，网页先显示首页并提示，仍保留之前的会话 ID 供下次恢复。选择项目但未发送首条消息时，不改变上一次的记录。主动断开会清除记住的 ID。

同一页面内切换会话会保留各自的草稿。直接发送或等待入队回执时，需等操作结束才能切换。点“刷新会话列表”会重新加载第一页。若加载到末页仍找不到当前会话，网页会暂停发送和排队，保留当前对话与草稿。

登录过期时，在原页面重新登录同一助手可找回草稿和重试记录，中途浏览示例也会保留。**整页刷新或关闭页面会丢失草稿和重试记录。** 点“断开连接”会清空当前工作区并注销本浏览器在此地址的登录。支持跨标签页通知的浏览器还会清空同一地址其他标签页里的草稿，其他设备不受影响。共享设备使用完毕请主动退出。

连接、读取列表或手动刷新对话最多等待 60 秒。直接发送最多等 5 分 30 秒。回复旁会随进度显示“发送中”“已接受”“生成中”等状态。若超时或回复中断，先点右上角“刷新对话”核对写回，网页不会自动重发。

- Codex 直接发送不按请求 ID 去重。断线后，网页会用已收到的轮次 ID 和发送时的原文核对当前会话。核对期间可以编辑输入，清空或粘贴原文都不会解除发送限制。确认完成后只清空未经编辑的原输入。如果没有收到轮次 ID，网页无法自动确认送达。请先核对原会话，确实需要重发时再点“允许重新发送”，然后手动发送。
- DSH 结果未知时，保留当前页面等待自动核对，也可手动刷新对话。若查到该请求已完成且有文字回复，网页只清除未经编辑的原输入。结果仍未知时，在同一会话重发原文会沿用上次请求 ID。发送不同正文，或在本轮确认失败、中止、无文字回复后再发送，都会使用新 ID。

### 在网页跟进桌面回复

保持网页位于前台。网页通常每 8 秒检查当前会话最近 3 轮，发现未结束的轮次后约每 3 秒再查。会话列表约每 24 秒更新一次，当前对话变化时也会更新。消息何时可见取决于原客户端何时写入历史。

DSH 新一轮结束后，网页会在同步时核对上次使用的模型和推理强度。如果列表只有缓存摘要，网页会再读取最近一轮来补全信息。模型查询失败时仍能查看对话，可点“刷新对话”重新核对。

Codex 历史暂缺某轮的结束记录时，网页会保留已经收全的回复，继续显示后续桌面消息。为核对这类回复，每次同步最多额外读一页（25 轮）。更早的结果要等读取范围覆盖该轮时才会更新。读到明确的失败或中止时，网页会显示最终状态。若两次核对都覆盖了该位置、间隔至少 8 秒且都找不到该轮，网页以原生历史为准。

浏览旧消息时保留当前位置，在底部时跟随新回复。切到后台暂停自动检查，回到前台立即检查。发送、手动加载和排队跟踪优先，网络异常时会放慢重试。列表暂时不可用时，网页仍会尝试读取当前会话。也可以点右上角“刷新对话”或左侧“刷新会话列表”手动核对。

### 让 Codex 桌面端收到新会话通知

默认模式通过独立的 Codex 进程读写本机记录。新会话已经保存时，打开的桌面侧栏仍可能没有更新，见 [Codex 的跨进程通知问题](https://github.com/openai/codex/issues/66304)。可以先用网页的“会话详情”核对工作目录与会话 ID。若需从命令行打开这条会话，在同一台服务器上运行 `codex resume 会话ID`，无需重发第一条消息。

在已运行共享 App Server 的 Unix 主机上，可让 SessionHub 和桌面端连到**同一个服务**。先在该主机上运行 `codex app-server daemon version`，确认服务运行中，使用输出中的 `socketPath`。下面的 Linux 示例从仓库根目录启动，路径仅作示例。

```sh
go run ./local-proxy/cmd/sessionhub serve -project . \
  -codex-socket "$HOME/.codex/app-server-control/app-server-control.sock"
```

- 仅连接本人信任的本机 Unix 套接字，路径必须为绝对路径。代理与服务须使用相同的 `CODEX_HOME`（默认 `~/.codex`）。`-codex-socket` 仅适用于 `serve` 的 Codex 模式，不能同时用 `-codex`。代理在开始监听和发出启动通知前先检查连接及数据目录，之后每次操作会重新解析套接字路径。连接失败不会改用独立进程或重发。
- 共享模式下，列表、历史、新建、续聊和排队都使用指定服务。已连接的客户端可收到新会话通知。首条消息落盘后才能从历史中核对标题和内容。桌面应用是否立即更新仍取决于客户端，切换模式不会补发旧通知。
- 若希望新会话归入桌面端已有的项目，请点同一服务器、同一目录下 Codex 项目的“＋”。全局“新建会话”使用独立目录。
- 代理在发送前检查会话是否忙。若 Codex 在模型请求失败后仍报告 `systemError`，代理会先核对最近一轮确实已失败，再允许手动发送新消息。网页不会自动重发。状态检查和提交属于两次操作，请避免两端同时按发送。停止 SessionHub 不会停止共享服务。

### 另一端正在使用 Codex 会话

原客户端持有写入权时，网页仍能读历史。若 Codex 在恢复目标会话时报告 `already has an active writer`，网页会保留草稿并显示“加入队列”。共享模式在提交前发现原会话正在处理其他轮次时，也会提供这个选项。看到这个按钮说明本次消息尚未提交。仅有普通占用提示时，请等当前操作结束再核对原会话。

- 希望原客户端继续处理时，点击一次“加入队列”。排队确认从代理生成时起有效 5 分钟。看到“已加入 Codex 队列”后，保持原会话打开，等待它处理。需要审批时，请回到原客户端操作。
- 希望由网页直接续聊时，先让原客户端释放会话，再点击发送。修改草稿、确认超时或收到同一地址其他标签页对这条会话的新发送通知后，网页会收起旧排队按钮，保留输入。旧请求的排队确认即使晚到，也不会替换新标签页的按钮。

排队需要支持 `thread/queue/add` 实验接口的 Codex，已用 Linux 上的 Codex CLI `0.177.3` 验证。网页最多等 30 秒接收入队回执。入队成功后可以写下一条草稿，跟踪结束前不能向该会话再发送消息。回执丢失或超时时，网页保留原文并核对历史，不会自动补发。即使下一条草稿和排队原文完全一样，迟到的回执也不会清除重新输入的文字。

从点击“加入队列”起，网页最多跟踪两分钟，先查最近 3 轮的消息 ID 和原文。如果新增轮次超过一页，网页还会沿分页补齐到之前读过的位置。切到其他会话或将网页放到后台会暂停自动检查，计时仍会继续。登录失效时自动检查会停止，重新登录后请手动核对。到期后若仍未确认，先在原客户端核对，或点“刷新对话”并按需加载更早的消息。点“停止跟踪”可解除当前页面的等待。**停止跟踪、刷新页面和关闭网页都不会撤回已入队的消息。**

## 从一个网页连接多台代理

需要同时查看 Codex 和 DSH，或在几台电脑间切换时，运行一个 `sessionhub-server`，再让各本机代理主动连接它。只用一台代理时可以继续运行原来的 `sessionhub serve`。统一后端的一个网页登录令牌可访问所有配置的来源，适合个人使用。

下面用同一台机器的两个进程验证。先在仓库根目录[构建网页](#在浏览器中续聊)，再用三个独立终端运行。示例使用 Bash 和 OpenSSL。先在终端一创建自己的配置目录和文件。若目录已存在，换一个新目录，避免覆盖已有配置。

```sh
mkdir -m 700 "$HOME/sessionhub-demo" && cat > "$HOME/sessionhub-demo/proxies.json" <<'JSON'
{
  "proxies": [
    {"proxyId":"office","name":"办公机","agent":"codex","tokenEnv":"OFFICE_CODEX"},
    {"proxyId":"office","name":"办公机","agent":"dsh","tokenEnv":"OFFICE_DSH"}
  ]
}
JSON
```

用 `openssl rand -hex 32` 分别生成三个不同的随机值，保存到自己的密码管理器。以下命令用隐藏输入读取它们。终端一依次输入网页令牌、Codex 连接令牌、DSH 连接令牌。启动后端后，在 [统一网页](http://127.0.0.1:3220/) 输入**网页令牌**，点击“连接统一后端”，此时两个助手都应显示离线。

```sh
read -rsp "网页令牌 " SESSIONHUB_TOKEN && echo
read -rsp "Codex 连接令牌 " OFFICE_CODEX && echo
read -rsp "DSH 连接令牌 " OFFICE_DSH && echo
SESSIONHUB_TOKEN="$SESSIONHUB_TOKEN" OFFICE_CODEX="$OFFICE_CODEX" OFFICE_DSH="$OFFICE_DSH" \
  go run ./server/cmd/sessionhub-server -config "$HOME/sessionhub-demo/proxies.json"
```

需要每次启动都收到**统一网页地址和同一把长期登录密钥**时，先[配置发件账号](#启动时发送登录邮件)并[生成密钥文件](../../local-proxy/docs/startup-mail.md#统一后端的长期网页密钥)，再在终端一的 `sessionhub-server` 命令末尾加 `-startup-mail -mail-key-file "$HOME/sessionhub-demo/mail.key"`。只加 `-startup-mail` 会发送一次性登录码。下方两个代理保留 `SESSIONHUB_MAIL_CONFIG=off`，这样每次启动整套服务只发一封邮件。代理断线重连不会触发后端发信。

终端二输入同一个 Codex 连接令牌。示例将当前项目添加到侧栏，关闭这次启动邮件，保留独立的本机直连端口。

```sh
read -rsp "Codex 连接令牌 " SESSIONHUB_PROXY_TOKEN && echo
SESSIONHUB_PROXY_TOKEN="$SESSIONHUB_PROXY_TOKEN" SESSIONHUB_MAIL_CONFIG=off \
  go run ./local-proxy/cmd/sessionhub serve -agent codex -listen 127.0.0.1:3221 \
  -server ws://127.0.0.1:3220 -proxy-id office -project .
```

装有 DSH 时，在终端三输入同一个 DSH 连接令牌。只使用 Codex 时，可在启动前从配置中删除 DSH 那一项并跳过此步。

```sh
read -rsp "DSH 连接令牌 " SESSIONHUB_PROXY_TOKEN && echo
SESSIONHUB_PROXY_TOKEN="$SESSIONHUB_PROXY_TOKEN" SESSIONHUB_MAIL_CONFIG=off \
  go run ./local-proxy/cmd/sessionhub serve -agent dsh -listen 127.0.0.1:3222 \
  -server ws://127.0.0.1:3220 -proxy-id office -project .
```

刷新统一网页的会话列表，按代理和助手筛选。即使目录和原生 ID 相同，两边也有各自的历史、输入和回执。停掉一个进程，刷新后另一个仍能使用。重新执行原命令后刷新即可确认已连接。后端重启时本机代理会自动重连，网页需要重新登录。**断线不会自动重发消息**，请先核对原会话。

跨机器部署时，每台机器使用稳定且不同的 `proxyId`。在后端指定 `-listen 主机名:3220 -tls-cert 证书链文件 -tls-key 私钥文件`，代理使用 `-server wss://主机名:3220`，浏览器使用对应的 HTTPS 地址。主机名应解析到后端的监听地址，客户端需信任与该名称匹配的证书。也可使用证书覆盖的 IP。只向各代理提供自己的连接令牌，无需开放它的直连端口。参数、数据保存范围及故障处理见[统一后端接口](../reference/session-api.md#统一后端)。

### 维护 Linux 上的 3220 双代理服务

以下命令适用于已迁移到用户级 systemd 的 HTTPS 实例。在仓库根目录运行，先按[网页构建说明](#在浏览器中续聊)安装依赖。部署时会构建 React 网页和两个 Go 程序。**切换或重启前请保存未发送的内容**，网页需要重新登录。

```sh
./scripts/status.sh      # 检查自启、证书、网页和两个代理
./scripts/deploy.sh      # 构建并切换，健康检查失败时尝试恢复旧版
./scripts/restart.sh     # 直接重启当前版本
./scripts/rollback.sh    # 与上一个版本互换，不回退数据库
journalctl --user -u sessionhub-3220.service -n 20
```

用户服务由 `sessionhub-3220.service` 带起 Codex 和 DSH，进程退出后等待 5 秒重试。无人登录时自启需要 `Linger=yes`。使用 Codex 还需要桌面端提供共享套接字。状态检查逐个确认三个服务正在运行，并验证网页入口脚本、代理连接和项目接口，不发送对话消息。

版本在 `~/.local/share/sessionhub/3220/releases/`，同级的 `current` 和 `previous` 指向当前和上一版本。数据库、代理凭据及 `settings.json` 由各版本共用。切换前会检查凭据、项目路径、可执行文件及证书，检查失败时保留正在运行的服务。部署、手动重启、回滚会尝试按 `~/.config/sessionhub/startup-mail.json` 发送地址和 `~/.config/sessionhub/3220-mail.key` 中的长期网页登录密钥。自动重启在 5 分钟内抑制重复发信。请单独检查日志中的邮件回执，服务可用不代表邮件已送达。

状态检查在证书剩余不足 14 天时提示。运行 `./scripts/deploy.sh --renew-cert` 可复用 TLS 私钥为原 IP 签发一年期自签名证书并部署。客户端需重新核对并信任新证书。回滚也会切回上一版证书。

<details>
<summary>仅首次从旧版 3220 临时服务迁移</summary>

需要 Python 3.10+、OpenSSL、用户级 systemd 和运行中的 `sessionhub-unified-3220.service`，其两个代理须随该服务停止。只导入本人管理的私有目录，其中应包含 `sessionhub`、`sessionhub-server`、`sessionhub.db`、`SessionHub-token.txt`、`codex.key`、`dsh.key`、`SessionHub-preview.crt`、`server.key`、`trusted.pem` 和 `proxies.json`。两个代理共用同一 proxyId，令牌变量分别为 `PREVIEW_CODEX_KEY` 和 `PREVIEW_DSH_KEY`。先核对上述邮件配置、收件人及长期密钥，将示例路径和 IP 换成实际值。脚本将当前仓库作为项目，记录 Node 和 DSH 路径，拒绝覆盖已有持久目录。

```sh
python3 -B scripts/sessionhub.py import-preview /path/to/private-preview 192.168.1.5 /path/to/dsh
python3 -B scripts/sessionhub.py install
./scripts/deploy.sh --replace-preview
./scripts/status.sh
```

每步成功后再继续。可用 `python3 -B scripts/test_sessionhub.py` 在临时目录运行部署回归测试，无需重启真实服务。导入时复制 SQLite 快照，切换前请勿变更代理注册配置。安装步骤启用新服务，最后的部署命令在构建成功后停止旧服务并启动新版。

</details>

## 在可信局域网中访问

**HTTP 会明文传输登录凭据和会话内容。** 只在可信的局域网中开启此模式。持有令牌的设备可以读取会话并发送消息。

在代理电脑上按[源码启动步骤](#在浏览器中续聊)构建网页，然后在仓库根目录运行以下命令。将 `192.168.1.5` 换成这台电脑的局域网私有 IP。默认端口被占用时，可在命令末尾加 `-listen 127.0.0.1:0` 使用空闲端口。若只想临时测试，可设置 `SESSIONHUB_MAIL_CONFIG=off` 关闭启动邮件。

```sh
go run ./local-proxy/cmd/sessionhub serve -lan 192.168.1.5 -project .
```

1. 在同一局域网的手机或电脑上打开终端中 `SessionHub LAN at` 后面的网址，例如 `http://192.168.1.5:3210/`。首次访问应看到带代理地址的登录页。
2. 核对网址后，在登录页粘贴代理的终端令牌或[邮件登录码](#启动时发送登录邮件)，点击“连接代理”。登录后能看到代理所在电脑的项目和会话。
3. 结束时在代理终端按 `Ctrl + C`，两个地址都会停止服务。重新运行不带 `-lan` 的命令可恢复仅限本机访问。

`-listen` 需要回环 IP 和端口，默认是 `127.0.0.1:3210`。将本机私有 IP 单独传给 `-lan`，不带端口，不能填 `0.0.0.0` 或公网 IP。两个入口共用实际端口、令牌和会话写入限制。如果第二个地址监听失败，代理会释放第一个地址并退出。

启用 `-lan` 后，代理只接受来自回环或私有 IP 的连接。若本机能打开而其他设备打不开，请检查两台设备之间是否允许互访，以及主机防火墙是否允许该局域网访问指定端口。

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

配置生效后，按使用方式选择发信的进程。

- [统一后端](#从一个网页连接多台代理)需在 `sessionhub-server` 命令中加 `-startup-mail`。默认网址只能在本机使用。手机访问时，用 `-listen` 指定局域网内可达的主机名或 IP 和端口，配置手机信任且与地址匹配的 TLS 证书。登录后可访问所有接入的来源。
- [直连代理](#在可信局域网中访问)运行 `sessionhub serve` 时自动读取配置。手机访问需启用 `-lan`。每个启用发信的代理都会单独发送自己的网址和登录码。

每次成功启动会尝试发送一封《SessionHub 启动通知》。打开邮件里的访问地址，在登录页粘贴完整的登录密钥。邮件不含主令牌或代理连接令牌。请勿转发。

| 邮件里的凭据 | 使用方式 | 单次网页登录有效期 |
| --- | --- | --- |
| 长期网页密钥 `SHK-` | 仅限同时指定 `-mail-key-file` 的统一后端。密钥无自动过期时间，可跨设备、跨重启反复登录。换密钥后重启才生效。 | 7 天 |
| 一次性登录码 `SHM-` | 直连代理或未指定密钥文件的统一后端。启动后 10 分钟内只能兑换一次。 | 1 小时 |

发件失败时服务仍可使用。如何指定程序路径、切换配置文件、处理授权问题或核对投递结果，见[启动邮件配置](../../local-proxy/docs/startup-mail.md)。

## 试用本地 Codex 原型

从源码运行需要 Go 1.22 或以上版本。续聊会沿用本机 Codex 的账号和配置。在 SessionHub 仓库根目录运行以下命令，将 `SESSION_ID` 换成列表中的 ID。所有命令选项都放在子命令之后、会话 ID 之前。可用 `-codex` 指定程序路径，Windows 上显式指定时请使用原生 `codex.exe`。

```sh
go run ./local-proxy/cmd/sessionhub list
go run ./local-proxy/cmd/sessionhub history SESSION_ID
go run ./local-proxy/cmd/sessionhub send SESSION_ID "继续分析昨天的问题"
```

`list` 请求 Codex 返回来源为 `cli`、`vscode`、`exec` 或 `appServer` 的未归档会话。只有 `list` 支持按工作目录筛选的 `-cwd`。`list` 和 `history` 默认每页 25 条，可用 `-limit` 调整。若 `nextCursor` 非空，保留原筛选条件，将游标传给同一命令的 `-cursor`。

`send` 按原会话 ID 直接续聊，向标准输出逐行写入 JSON 事件。检查进程退出码和 `turn/completed` 中的状态。失败时诊断写入标准错误，事件流可能没有结束事件。命令行不提供“加入队列”操作。遇到写入占用时可改用[网页确认排队](#另一端正在使用-codex-会话)。

## 试用本地 DSH 代理

使用创建原会话的系统用户和相同的 `DSH_HOME`。Linux 已用 `0.2.2-rc.1` 和 `0.2.2-rc.5` 验证新建与续聊。将 `dsh` 加入 `PATH` 或用 `-dsh` 指定启动器路径，Windows 支持原生程序和 npm 的 `dsh.cmd`。从仓库根目录运行，将 `SESSION_ID` 换成列表返回的原生 ID，`followup-001` 换成本次新提问的唯一标识。

```sh
go run ./local-proxy/cmd/sessionhub list -agent dsh
go run ./local-proxy/cmd/sessionhub history -agent dsh -limit 10 SESSION_ID
go run ./local-proxy/cmd/sessionhub send -agent dsh -request-id followup-001 SESSION_ID "继续昨天的问题"
```

每次执行 `list`、`history` 或 `send` 都会启动一个临时 DSH Web Host，命令结束时关闭。`serve -agent dsh` 则在整个服务期间共用一个 Host。列表和历史都支持 `-limit` 和 `-cursor`。历史按轮次从新到旧排列，每轮保留用户和助手的文本，按页读取可用的用户图片，省略工具记录和系统提示。

网页优先恢复上次打开的会话。无法恢复时，优先打开首页中有内容、无需升级的普通会话，其次选择有内容的普通会话，最后才选第一条。列表仍保留空白会话、子会话和旧格式会话。标有“子会话”的记录只供查看，要追问请打开父会话。若提示需要升级，请先在原生 DSH 中完成迁移，再刷新会话列表。SessionHub 不会自动迁移。

列表按 DSH 记录的当前工作目录 `cwd` 筛选，命令行选项为 `-cwd`。如果会话切换过目录，列表还会显示不同的创建目录 `originalCwd`。代理在提交新消息前核对当前目录，并在 `turn.accepted` 中返回 `cwd`。找不到会话或当前目录不可用时，代理会报错并停止提交。

`-request-id` 仅适用于 DSH 的 `send`。省略时代理会自动生成，收到 `turn.accepted` 后可从中读取 `requestId`。需要在收到回执前也能重试时，请提前指定。结果未知时，重试需保留相同的会话 ID、请求 ID 和原文。已结束的请求会返回原轮次的回复或错误，后续轮次等待输入也不影响重放。改写问题或开始新一轮时请换一个请求 ID。详见 [DSH 重试与失败](../reference/session-api.md#dsh-重试与失败)。

## 启动本地 HTTP 接口

每个代理进程服务一个助手，默认使用 Codex。可在仓库根目录的两个终端分别启动。代理默认只监听本机回环地址。启用启动邮件时，两个进程会分别尝试发送各自的通知。

```sh
go run ./local-proxy/cmd/sessionhub serve -project .
go run ./local-proxy/cmd/sessionhub serve -agent dsh -listen 127.0.0.1:3211 -project .
```

已[构建网页](#在浏览器中续聊)时，分别打开 [Codex 网页](http://127.0.0.1:3210/) 和 [DSH 网页](http://127.0.0.1:3211/)，使用对应进程的令牌。默认主令牌每次启动时随机生成并输出到标准错误。启动前设置非空的 `SESSIONHUB_TOKEN` 可以固定主令牌，值不能包含空格、制表符或换行。即使主令牌固定，重启代理也会使之前的浏览器登录失效。

| 方法 | 路径 | 输入与输出 |
| --- | --- | --- |
| `GET` | `/api/v1/browser-session` | 网页恢复登录。有效时返回 `200`，无有效登录时返回 `204`。 |
| `POST` | `/api/v1/browser-session` | 网页用主令牌或一次性登录码换取 HttpOnly Cookie。 |
| `DELETE` | `/api/v1/browser-session` | 撤销当前浏览器登录并清除 Cookie。 |
| `POST` | `/api/v1/mail-login` | 用 `Authorization: Bearer 登录码` 兑换独立的临时 `token`，无需正文。失效或重复兑换返回 HTTP `401`。 |
| `DELETE` | `/api/v1/mail-login` | 携带本次兑换的临时令牌，主动结束登录。成功返回 HTTP `204`，主令牌不受影响。 |
| `GET` | `/api/v1/projects` | 返回可新建独立会话的助手和按配置顺序排列的项目。 |
| `POST` | `/api/v1/projects/{id}/sessions` | 使用助手、历史项目或预设项目的新建标识，发送 `{"text":"第一条消息"}`。先返回 `session.created`，随后逐行返回首轮事件。 |
| `GET` | `/api/v1/sessions` | 可传 `cwd`、`limit`、`cursor`。返回会话列表和下一页游标。可新建的历史项目带 `historyProjectId`。 |
| `GET` | `/api/v1/sessions/{id}/history` | 可传 `limit`、`cursor`。返回原会话的历史和下一页游标。 |
| `POST` | `/api/v1/sessions/{id}/messages` | 请求正文为 `{"text":"继续分析昨天的问题"}`。回复逐行返回 JSON 事件。 |
| `POST` | `/api/v1/sessions/{id}/queue` | 仅在 Codex 返回 `active_writer` 后由用户确认，传原始 `text` 和本次冲突返回的 `requestId`。 |

非网页客户端访问项目和会话接口时使用 `Authorization: Bearer TOKEN`，可传主令牌或兑换的临时令牌。网页使用同源请求，浏览器登录和后续 Cookie 请求都带 `X-SessionHub: web`。发送消息时使用 `Content-Type: application/json`。收到 `turn.accepted` 后继续读取事件，按 `turn/completed` 中的状态或 `turn.error` 判断结果。字段、示例、状态码和重试条件见[会话 HTTP 接口](../reference/session-api.md)。

## 单独开发网页

前端使用 React、TypeScript 和 Vite。目录分工与请求流程见[网页与本机代理](../implementation-details/web-client.md)。首次开发时在仓库根目录运行 `pnpm --dir web install --frozen-lockfile`。运行 `pnpm --dir web dev` 后，打开 Vite 输出的网址，默认是 [127.0.0.1:5173](http://127.0.0.1:5173/)。可直接打开 [只读示例](http://127.0.0.1:5173/#/examples) 预览布局，示例页无需启动代理。

需要连接真实会话时，在另一个终端的仓库根目录启动本机代理。以下 Linux 和 macOS 示例使用独立端口并临时关闭启动邮件。

```sh
SESSIONHUB_MAIL_CONFIG=off go run ./local-proxy/cmd/sessionhub serve -listen 127.0.0.1:3213 -project .
```

打开 Vite 首页，用这个代理的令牌登录。[Vite 配置](../../web/vite.config.ts)把同源的 `/api/v1/` 请求转给 `127.0.0.1:3213`。如果代理改用其他端口，例如 3220，重启前端时运行 `SESSIONHUB_DEV_PORT=3220 pnpm --dir web dev`。开发服务器默认只监听回环地址。手机访问请使用[打包后的局域网入口](#在可信局域网中访问)。

## 网页回归测试

在仓库根目录运行 `go test -count=1 ./...` 检查静态资源路由、双地址监听、模拟启动邮件、登录与排队。安装前端依赖后，运行 `pnpm --dir web test` 检查流式解析、历史合并和 Markdown 渲染。[浏览器脚本](../../web/tests/test-web.cjs)可分别检查编译后的网页和 Vite 开发模式，覆盖手机与桌面布局、保持登录、项目选择、新建会话、历史分页、草稿、排队及断线重试。

[网页与局域网验收](../testing/web-session-roundtrip.md)提供可复跑命令、独立测试端口、跨设备操作和实测记录。[长会话测试](../../web/tests/long-chat.cjs)检查滚动和阅读位置，[缓存切换测试](../../web/tests/cached-switch.cjs)检查后台刷新期间的输入和发送限制。自动回归使用临时服务，关闭或模拟真实发信。[多代理回归](../../web/tests/multi-proxy.cjs)使用临时后端、三个本机代理和模拟助手，检查重名会话隔离、掉线与重连。

## Windows 验收

在 Windows 上从仓库根目录运行以下命令，生成带网页的 `sessionhub.exe`。

```powershell
pnpm --dir web install --frozen-lockfile
pnpm --dir web build
go build -o sessionhub.exe ./local-proxy/cmd/sessionhub
```

DSH 的独立测试使用临时会话，步骤见 [DSH 续聊实验](../testing/dsh-session-roundtrip.md#自动回归测试)。

在 Linux 和 Wine 11 中已验证 Codex CLI `0.177.3` 的原会话读写。Wine 测试使用 Windows x64 版代理和 Codex、独立的 `CODEX_HOME` 与本机模拟模型。为避开 Wine 首次创建安装 ID 时的文件锁错误，测试预先写入了临时安装 ID。验收脚本由 Linux PowerShell 7 驱动。Windows 真机、真实账号和网页远程访问仍待验收。

### 在 Windows 上验证 Codex 旧会话

先让其他客户端释放测试会话。用 PowerShell 5.1 或更高版本，在仓库根目录运行[验收脚本](../../local-proxy/scripts/test-windows-codex.ps1)。使用上一步生成的 `sessionhub.exe`。

```powershell
.\local-proxy\scripts\test-windows-codex.ps1 -ProxyPath .\sessionhub.exe
```

未传 `-SessionId` 时，脚本会展示列表首页并提示输入 ID。请选择已有历史且可以追加测试消息的会话。也可以传 `-SessionId` 直接指定会话，脚本会自动翻页查找。若 Codex 无法从 `PATH` 找到，可以用 `-CodexPath` 指定原生 `codex.exe` 路径。

脚本通过 CLI 和本机 HTTP 分别列出会话、读取历史并发送一条测试消息。它按事件流中的 `turnId` 核对最新一页历史，要求两轮 ID 不同、状态均为 `completed`、每条测试消息只出现一次且随后有助手回复。续聊前的最近一轮也必须仍能读到。完整通过时，原会话会新增两轮对话，终端最后显示 `PASS SessionHub acceptance (会话 ID)`。若中途报错，请先查看原会话再决定是否重跑。

HTTP 验收使用临时回环端口和独立令牌，显式关闭启动邮件，并检查未带令牌时返回 `401`。脚本结束时会停止它启动的服务。

只想检查验收脚本的判断逻辑时，在仓库根目录运行 [PowerShell 回归测试](../../local-proxy/scripts/test-windows-codex.Tests.ps1)。它使用模拟事件和历史，无需安装 Codex，也不会写入会话。

```powershell
.\local-proxy\scripts\test-windows-codex.Tests.ps1
```
