# DSH 本地历史与远程原会话续聊实验

本实验验证 SessionHub 能否打开 Windows 上由 DeepSeek Harness（DSH）创建的旧会话，并让远程发出的消息由本机 DSH 写入同一条会话。以原生会话 ID、工作目录和 DSH 重新读取到的消息为准。

## 实验采用的接入方式

SessionHub 使用本机 **DSH Web Host** 创建、读取和续聊会话。Linux 已验证默认 `standard` 预设的 Web 会话。Windows 桌面会话能否沿用原预设仍待真机验证。以下 DSH 引用对应实验版本 `0.2.2-rc.5`。

运行代理的系统用户需要能启动 DSH，并使用创建原会话时的 `DSH_HOME`。Windows 可使用[独立 npm CLI](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/apps/cli/package.json) 或[桌面端注册的命令](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/apps/desktop/README.md)。该版本的独立 npm 包要求 Node.js 24.9.0 或更高版本。桌面端和 CLI [共享数据目录](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/apps/desktop/README.md#L386)，但 `desktop` 和 `web` 各自加载插件与预设。使用自定义预设时需单独验证 Web Host 能否加载它。

| 操作 | 代理实际行为 |
| --- | --- |
| [启动 Host](../../local-proxy/internal/dsh/host.go) | 每次 CLI 操作或每个 `serve` 进程启动一个 `dsh --profile web --no-open --host 127.0.0.1 --port 0`。代理用启动链接建立本机连接，链接和 Host 的 Cookie 留在本机。 |
| [列出会话](../../local-proxy/internal/dsh/list.go) | `session/list` 返回可见会话摘要。代理按当前目录筛选，再用上一页最后一条会话的原生 ID 作为游标分页。 |
| [读取历史](../../local-proxy/internal/dsh/history.go) | 代理向 `session/events` 请求每页最多 50 条消息，跨页拼成轮次，按 `limit` 返回，默认 25 轮。下一页从本页最早一轮的起始序号往前读。 |
| [查看子会话](../../local-proxy/internal/dsh/subagent_test.go) | 仅当列表明确给出 `origin=subagent` 和直接父会话 ID 时，代理用父子会话 ID 共同寻址。命令行直接读取遇到占用时，先向 DSH 核对父子关系，再决定是否重试读取。普通分支仍使用自己的会话 ID。 |
| [独立会话与项目新建](../reference/session-api.md#可选项目与新建会话) | 首条消息由代理在 `~/.sessionhub/dsh/` 下分配独立目录，或使用历史项目、预设项目的目录。调用 `session/create` 后核对 DSH 实际目录。直连网页先收到带原生 ID 和 `requestId` 的 `session.created`，再接收首轮消息事件。 |
| [发送或重放](../../local-proxy/internal/dsh/send.go) | 代理先从摘要核对当前目录，必要时查询 `session/projections`。有请求 ID 时先查历史。若已结束就重放原结果，否则在提交前检查目录是否可用。收到 `session/prompt` 的 `accepted` 后仍须通过 `session/wait` 和历史核对目标轮次。 |

新建时由代理生成 `requestId`。若没收到新会话 ID 就断线，先刷新列表核对，重复请求创建可能产生另一条会话。续聊时网页在发送前生成 `requestId`。CLI 和 HTTP 的续聊调用方若要在收到回执前也能重试，应提前指定请求 ID。重试需沿用原生会话 ID、请求 ID 和原文。分支中继承的父会话记录可以阅读，代理不会把它当作本分支的回执。DSH 会从原会话事件恢复已接收的请求 ID。再次收到同一个 ID 时可能仍然返回 `accepted`。如何区分重放、等待输入与失败，见 [DSH 重试与失败](../reference/session-api.md#dsh-重试与失败)。

上游实现见 [Web Host 启动文档](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/bundle/web-app/README.md)、[会话控制器](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/api/session-controller/README.md)和[请求接收源码](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/api/session-controller/src/commands.ts#L390)。升级 DSH 后需复跑集成测试。

## 其他接入方式的对照实验

以下方案均未接入 SessionHub 的 `-agent dsh`。使用代理无需安装 CC Switch、SDK 或 ACP 客户端。

| 用途 | 做法 | 依据与边界 |
| --- | --- | --- |
| 代理直接读取本地文件 | 若需要在 DSH Host 停止时浏览，可提取 CC Switch `v4.0.45` 的 DSH 只读模块，编进代理。按用户实际使用的 `DSH_HOME` 定位默认 `sessions` 目录，未设置时使用 `~/.dsh/sessions`。 | 上游 Rust 代码选择每个会话目录中最高代数的 `session.vN.jsonl` 或 `.jsonl.zstd`，支持连续压缩帧和正在追加的不完整尾部。提取时接入代理的会话类型、路径配置和正文转换。复制源码时随发行物保留 MIT 许可和版权声明。[读取实现](https://github.com/farion1231/cc-switch/blob/v4.0.45/src-tauri/src/session_manager/providers/dsh.rs) · [MIT 许可](https://github.com/farion1231/cc-switch/blob/v4.0.45/LICENSE) |
| 兼容会话的一次性续聊 | 以原工作目录为子进程工作目录，沿用同一用户的 `DSH_HOME`，调用 `dsh --profile headless --session-id … --json -`。通过标准输入传正文。 | 适用于 headless 能加载的会话，已实测可继续 headless 创建的旧记录。在 `0.2.2-rc.5` 上，默认 Web `standard` 会话被拒绝。该版本的 headless 默认停用已保存的 GUI 登录和 API Key。合成会话兼容性与真实登录分别记录。[CLI 用法](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/docs/cli-help.zh.md#dsh-headless) · [Headless 凭据与续聊](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/bundle/headless/README.zh.md) |
| 交互式审批与其他接入面 | 若需通过 SDK 回答网页上的工具审批或 DSH 提问，验证 SDK 是否能恢复目标应用创建的原会话。 | SDK 有审批回调及 `resumeSession`。SDK 的 `session/query` 提交输入。ACP 能列出可恢复的根会话，提交新消息并接收新事件，恢复时不重放旧正文。[SDK 客户端](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/sdk/client/README.md) · [SDK 协议](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/sdk/protocol/README.md) · [ACP 接口](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/acp/acp/README.md) |

若后续实现离线读取，计划先支持默认 JSONL 持久化。DSH 还支持可选 SQLite 持久化和自定义存储根目录。若用户配置了其他后端，计划显示本次读取范围或兼容性提示。CC Switch 读取器有 128 MiB 上限，只识别带代数的文件名，并跳过目录链接。无法解析的单条会话应能与空会话或扫描失败区分。[DSH 持久化说明](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/docs/subsystems/persistence.md) · [CC Switch 读取器](https://github.com/farion1231/cc-switch/blob/v4.0.45/src-tauri/src/session_manager/providers/dsh.rs)

## 自动回归测试

以下命令在 SessionHub 仓库根目录运行。默认执行 `go test -count=1 ./...`，无需安装 DSH。测试覆盖工作目录、跨页拼接、请求重试、分支继承、回复归属和模型错误码。[进程测试](../../local-proxy/cmd/sessionhub/serve_test.go)会启动临时 Host，检查正常关闭、意外退出和未完成请求的取消。系统禁止监听回环地址时，该测试会显示 `SKIP`。Windows 还会验证带中文和空格路径的 `.cmd` 启动器及子进程退出。

要跑[真实 Web Host 集成测试](../../local-proxy/internal/dsh/roundtrip_test.go)，准备好 `dsh` 版本 `0.2.2-rc.1` 或 `0.2.2-rc.5` 和本机回环端口。测试创建临时的 `DSH_HOME`、两个会话及本地模型桩，无需登录。在 Linux 上执行以下命令。

```sh
SESSIONHUB_TEST_DSH=dsh go test -count=1 -v ./local-proxy/internal/dsh -run TestWebHostRoundTrip
```

在 Windows PowerShell 中执行以下命令。若启动器不在 `PATH` 上，将 `dsh` 换成 `dsh.cmd` 或 `dsh.exe` 的完整路径。

```powershell
$previousDsh = $env:SESSIONHUB_TEST_DSH
try {
    $env:SESSIONHUB_TEST_DSH = 'dsh'
    go test -count=1 -v ./local-proxy/internal/dsh -run TestWebHostRoundTrip
} finally {
    $env:SESSIONHUB_TEST_DSH = $previousDsh
}
```

预期看到 `PASS: TestWebHostRoundTrip`。未设置环境变量时该用例会显示 `SKIP`。测试使用会话 A 和对照会话 B，依次检查以下行为。

1. 先通过代理的预设项目接口分别新建 A、B，核对 `session.created` 和 `turn.accepted` 的原生 ID。A 在第一轮通过 `working_directory` 切换到子目录。此时 A、B 各有一轮。另一个 Host 可以读取 A，写入时收到占用提示。
2. 释放占用后向 A 发送追问，回执中的 `cwd` 指向子目录。此时取回已完成的上一轮能成功，另一条新消息收到 HTTP `409`。
3. 在模型回复前断开 HTTP，使用相同的 `requestId` 和原文重试。重启 Host 后按子目录筛选，再重试一次。模型只收到一次追问，A 只增加一轮问答，B 保持原样。
4. 子测试会在 A 开启第三轮，让它等待用户回答，再取回第二轮的追问。代理返回第二轮的 ID、回复和完成事件。此时 A 有两轮已完成的对话和一轮 `inProgress`，重放没有新增轮次。

### 原生工具审批

按[审批回归步骤](web-session-roundtrip.md#工具审批回归)启动[隔离测试](../../local-proxy/internal/dsh/approval_integration_test.go)。只读会话请求单次工作区写入时，允许后应出现目标文件，拒绝、关闭审批功能、断线和停止均不应创建文件。另一条使用相同工具调用标识的会话应仍在等待。[HTTP 联调](../../local-proxy/internal/dsh/approval_http_test.go)在首条消息的响应流保持打开时分别提交停止和授权，核对只有授权后才生成 `report.md`，令牌重放返回 409。普通提问仍需到原客户端处理。

## 网页只读检查

准备有普通会话、子会话和空白会话的独立 `DSH_HOME`，按 [DSH 启动步骤](../guides/usage.md#试用本地-dsh-代理)配置启动器，按[源码运行说明](../guides/usage.md#在浏览器中续聊)安装网页依赖。在仓库根目录的 Bash 里运行以下命令。代理随机选择本机端口并关闭启动邮件。

```sh
pnpm --dir web build
SESSIONHUB_MAIL_CONFIG=off go run ./local-proxy/cmd/sessionhub serve -agent dsh -listen 127.0.0.1:0 -project .
```

用新的浏览器配置打开终端显示的地址，用本次令牌登录，检查以下结果。结束后按 `Ctrl + C` 停止测试代理。

1. 标签页应显示“DSH · SessionHub”。若首页存在有内容、无需升级的普通会话，网页应优先打开其中第一条。对照 DSH 上次使用的模型和推理强度，无记录的字段应隐藏。
2. 从侧栏打开有消息的子会话，核对正文，刷新后应回到同一条记录。输入框显示只读说明，发送不可用。若 DSH 无法验证子会话信息，网页应提示查看父会话。切回普通会话后提示消失。选择空白普通会话后，若无需升级，输入框应可编辑。
3. 若列表中有 DSH 标记为 `migration-required` 的普通会话，确认仍能选中，输入框提示先在 DSH 中升级。此项检查无需执行迁移，也不要向个人会话发送验证消息。

## Windows 复跑步骤

1. 用普通 Windows 用户准备一个路径含空格或中文的测试工作区。在 DSH 桌面版新建两条对话 A、B，分别发包含 `DSH-会话-A` 和 `DSH-会话-B` 的短消息。等两轮完成，记录两个原生 ID、工作目录、DSH 版本和数据目录。退出桌面端，再开始续聊验证。
2. 在同一 Windows 用户的 PowerShell 中，从任意目录运行下面两条命令。记录选中的 DSH 命令位置与版本。使用自定义数据目录时，代理启动 `dsh` 时使用同一个 `DSH_HOME`。

   ```powershell
   Get-Command dsh -All
   dsh --version
   ```

3. 在 PowerShell 切换到 A 的原工作目录。先启动同版本的 DSH Web Host，临时使用本机回环地址和随机端口。在同一台 Windows 上打开命令输出的本地链接，查看 A 的原文，发一条包含 `LOCAL-CHECK-A` 的追问。随后关闭 Web Host，重新打开桌面版，确认同一条会话能看到这轮问答，再关闭桌面版。若旧会话不可见或无法续聊，记录实际存储目录、Agent 预设和错误。

   ```powershell
   dsh --profile web --no-open --host 127.0.0.1 --port 0
   ```

4. 按 [Windows 验收](../guides/usage.md#windows-验收)编译代理，在放有 `sessionhub.exe` 的目录中打开 PowerShell。将 `SESSION_ID_A` 换成 A 的原 ID。先执行列表和历史命令，确认旧消息包含 `LOCAL-CHECK-A` 后再执行两次发送。两次使用同一个请求 ID。重新打开桌面版后，相比本步骤开始时，A 只能多一轮问答，B 的消息数不变。每次从头复跑时重新生成请求 ID。

   ```powershell
   .\sessionhub.exe list -agent dsh
   .\sessionhub.exe history -agent dsh SESSION_ID_A
   $requestId = [Guid]::NewGuid().ToString('N')
   .\sessionhub.exe send -agent dsh -request-id $requestId SESSION_ID_A "Reply with PROXY-CHECK-A"
   .\sessionhub.exe send -agent dsh -request-id $requestId SESSION_ID_A "Reply with PROXY-CHECK-A"
   .\sessionhub.exe history -agent dsh SESSION_ID_A
   ```

5. 用下表验证本机能覆盖的异常情况。记录实际使用的 `DSH_HOME`、版本、会话 ID、工作目录、运行入口和结果。发布实验记录时仅引用测试会话与脱敏诊断。
6. 关闭持有测试会话的 DSH 进程。在放有 `sessionhub.exe` 的目录中打开 PowerShell，按[局域网访问说明](../guides/usage.md#在可信局域网中访问)启动代理。将 `192.168.1.5` 换成这台 Windows 电脑的私有 IP。把 `C:\测试项目` 换成已存在的测试工作区。下例将它添加到侧栏，选择空闲端口并临时关闭启动邮件。该模式使用明文 HTTP，仅在可信局域网内运行。

   ```powershell
   $previousMail = $env:SESSIONHUB_MAIL_CONFIG
   try {
       $env:SESSIONHUB_MAIL_CONFIG = 'off'
       .\sessionhub.exe serve -agent dsh -listen 127.0.0.1:0 -lan 192.168.1.5 -project "C:\测试项目"
   } finally {
       $env:SESSIONHUB_MAIL_CONFIG = $previousMail
   }
   ```

7. 在同一局域网的另一台设备打开终端显示的 `SessionHub LAN at` 网址。在独立登录页输入代理令牌，点击“连接代理”。刷新后检查是否仍已登录。点测试项目旁的“＋”发送 `DSH-NEW-C`，记录 C 的原生 ID。再点全局“新建会话”发送 `DSH-NEW-D`，核对 D 的原生 ID 和创建目录。打开 A，核对原生 ID 和旧消息，发「请引用会话标记，并在回复中写出 REMOTE-CHECK-A。」检查网页回复，在代理终端按 `Ctrl + C` 释放会话，再次打开 DSH，按 ID 核对 A 只增加了一轮、B 的消息数仍相同，C、D 分别保存了自己的首轮消息。

## 预期结果

| 用例 | 操作 | 通过条件 |
| --- | --- | --- |
| 安装前历史 | 在代理安装前由 Windows DSH 桌面端创建 A、B，再从远程网页打开 A。 | A、B 均可列出。A 的原生 ID、原工作目录和旧消息正确，正文未串入 B。 |
| 从预设项目新建 | 使用 `-project` 指定一个工作区，点项目旁的“＋”并发送 `DSH-NEW-C`。 | 会话 C 的起始目录和所选项目一致。网页不会浏览其他目录，A、B 都没有收到这一条。 |
| 独立会话 | 点全局“新建会话”并发送 `DSH-NEW-D`。 | D 位于 `%USERPROFILE%\.sessionhub\dsh\` 下的独立子目录。工作目录变更后仍按创建目录归入“独立会话”。 |
| 同一条会话续聊 | 用网页向 A 发一次追问，关闭并重新打开 DSH。 | A 的原生 ID 保持不变，原应用中出现一次用户消息和对应回复，B 未收到新消息。 |
| 切换工作目录 | 在 DSH 中让 A 切换到一个已有子目录，关闭并重开 Host，再按子目录筛选和续聊。 | 列表和发送回执的 `cwd` 指向子目录，列表的 `originalCwd` 保留创建目录。如果当前目录已移除，代理在提交前报错。 |
| 路径、存储与版本 | 复跑默认目录和自定义 `DSH_HOME`，包括中文或空格路径。在同一数据目录下分别用 Web Host 和代理查看测试会话。 | 代理能列出 Host 返回的会话，并读到对应历史。记录 Host 版本和不兼容项。代理不直接扫描文件，无法单独报告 Host 未列出的损坏记录。 |
| ID 或目录失效 | 向不存在的 ID 发送，或在独立测试环境让 A 记录的当前目录不可用后提交新请求。 | 代理报错，没有创建替代会话或把消息交给 B。`-cwd` 只筛选列表，发送时不能用它指定另一个目录。 |
| 预设与凭据 | 使用桌面默认预设的会话和一条使用自定义预设的会话。让 Web Host 使用同一测试账号和数据目录，再检查 headless 对照。 | 兼容的会话沿用已保存的预设和权限。预设缺失、模型凭据不可用和等待审批分别显示，网页以写回结果确认续聊。 |
| 会话被占用 | A 正由桌面端持有时，在远程网页打开它并尝试续聊。 | 旧记录仍可读取时展示历史。写入返回 `session/writer-held` 时，网页提示会话被占用，并保留待发送内容。 |
| 断线重试 | 网页向 A 发消息后，在收到确认前断网。保留当前页面，恢复网络后先点“刷新对话”，若结果未知再重试原文。另用 [HTTP 接口](../reference/session-api.md#dsh-重试与失败)预先指定请求 ID，重启 Host 后携带相同 ID 和正文重试。 | A 中只出现一次用户消息和对应回复，B 维持原记录。网页刷新整页或主动断开会清除本页保存的请求 ID，跨进程测试使用预先记录的 ID。 |
| 已结束但没有有效回复 | 运行[代理测试](../../local-proxy/internal/dsh/adapter_test.go)和[浏览器回归](web-session-roundtrip.md#浏览器)，覆盖无错误码中止和同轮追问后无新回答。 | 代理的 `turn.error` 包含原 `turnId` 和 `requestId`。网页保留草稿，手动重发生成新 ID。此前的回答不计作这次追问的回复。 |
| 取回已完成的回复 | 在 A 的下一轮正在生成或等待用户输入时，按上一轮请求 ID 和原文重试。 | 返回上一轮的回复和完成事件。下一轮不受影响，历史没有重复写入。 |
| Host 意外退出 | 启动专用测试代理，在列表可用后结束它启动的测试 Host。 | 代理释放端口，以非零状态退出并提示重启。重启后可按原请求 ID 核对写回。 |

## 实测结果

2026-12-01，在 Linux 临时目录安装官方 npm 包 `@deepseek-ai/dsh@0.2.2-rc.5`，使用 Node.js `24.17.0`。用独立 `DSH_HOME` 确认 `dsh --version`、headless 和 ACP 的帮助输出。该发布包声明 Node.js `>=24.9.0`，实验版本与仓库 `master` 的开发版本分别记录。

- 使用 ACP 启动、创建并关闭测试会话，发现保存为 `session.v4.jsonl.zstd`。重启 ACP 后，能按原 ID 列出并恢复会话，原工作目录含中文和空格。该检查没有发模型请求。
- 用仅监听本机回环地址的模型桩和测试凭据，通过 headless 创建 A、B，退出进程后按 A 的 ID 发一次追问。模型桩收到 A 的旧消息和追问，未收到 B 的旧消息。逐帧解压确认 A 的原日志只追加一次追问和对应回复，B 的日志字节未变，会话总数仍为两条。用 Node.js `zstdDecompressSync` 一次解整份文件时，在此次环境只得到首帧，因此实验按帧读取。
- 用不存在的会话 ID 和错误工作目录分别续聊，两个命令均失败，模型桩没有收到新请求，磁盘上没有新建替代会话。
- 用相同版本的 DSH Web Host 和本机模型桩创建 A、B，两条都使用默认 `standard` 预设。关闭 Host 后，headless 按 A 的原 ID 续聊时报告无法加载 `standard`，模型桩没有收到请求。重启 Web Host，通过其会话接口读取 A 的旧原文并按原 ID 发追问。再次启动 Host 后，原 ID 下有一次追问和对应回复，B 的事件列表一致，两条会话的 ID 均未改变。
- 将模拟 API Key 只保存在独立 `DSH_HOME` 的 `.credentials.yaml` 中，清除 Web Host 启动环境中的 API Key，再复跑创建、续聊和重开验证。Web Host 仍通过，说明此路径可使用 DSH 保存的 API Key。真实桌面账号登录的复用仍待验证。[DSH 本地凭据存储](https://github.com/deepseek-ai/deepseek-harness/blob/dsh-v0.2.2-rc.5/packages/credentials/credentials-local/README.md)

2026-12-05，在 Linux 上以同一个 `0.2.2-rc.5` 发布包补测请求重试和写入占用。继续使用临时 `DSH_HOME` 和本机模型桩。

- 模型生成期间向同一会话重发相同 `requestId`，两次都得到 `accepted`。目标会话只追加了一次追问和对应回复，模型桩只收到一次该追问。重启 Host 后再次提交相同 ID，仍只保留原来的一次写入。用相同 ID 提交不同正文也会得到 `accepted`，历史保留第一次的正文。
- 第一个 Web Host 持有会话时，第二个 Web Host 可以读取旧历史，写入返回 `session/writer-held`。退出第一个 Host 后，新 Host 可以接管同一条会话。本次验证覆盖两个 Web 进程，Windows 桌面端参与的占用场景还需复跑。
- 当时尚未接入 SessionHub 代理，测试仅覆盖 DSH 自身。

2026-12-12，使用 DSH `0.2.2-rc.5`、Node.js `24.17.0` 及本机模型桩复跑 [SessionHub 代理](../../local-proxy/internal/dsh/)。

- Linux 通过 CLI 和本机 HTTP 验证了按工作目录筛选、列表和历史翻页、原 ID 续聊、占用返回 HTTP `409`、断线重试以及重启后的去重。使用原请求 ID 更改正文时，代理报告不匹配。不存在的 ID 没有创建替代会话。
- Linux 和 Wine 11 中的 Windows x64 测试程序均跑通 `TestWebHostRoundTrip`。Wine 使用 Windows 版 Node.js、带空格路径的 `dsh.cmd` 和独立数据目录。A 切换到子目录后，发送回执和重启后的列表都显示该子目录，列表保留创建目录。断线重试的追问只写入一次，B 的历史不变。
- 两个平台都能在后续轮次生成回复或等待用户输入时取回上一轮的回复。生成期间并发提交新消息返回 HTTP `409`。
- Linux 上让模型桩分别返回 HTTP `400` 和 `401`，代理保留了 DSH 的 `INVALID_REQUEST` 和 `AUTH` 错误码。结束独立测试用的 Web Host 后，代理停止监听，以退出码 `1` 退出并提示重启。
- 仍待验收 Windows 真机、桌面端创建的会话、自定义预设、真实账号、桌面端参与的写入占用及跨设备网页。代理当前通过 Web Host 读取文本，未实现独立离线文件读取器。

2026 年 12 月 12 日，在 Linux 上使用独立数据目录和本机模拟模型，从网页选择项目新建两条 DSH 会话。只给第一条追加追问，刷新后按 ID 读取，两条会话分别有两轮和一轮。关闭重开 Chromium 后登录仍有效，主动断开后重新显示登录页。

同日在 Linux 复跑 `TestWebHostRoundTrip` 和[浏览器回归](web-session-roundtrip.md#实测结果)。断线重试阶段 A 只增加一轮，重开后可读，B 保持原样。随后在 A 开启第三轮并等待输入，重放第二轮没有新增消息。模拟事件覆盖了无错误码中止、追问后没有新回答和断网后沿用请求 ID。代理在模拟 Host 退出时取消未完成请求，相关生命周期用例在竞态检测下连续通过 6 次。

2026 年 12 月 13 日，在 Linux 上用 DSH `0.2.2-rc.1` 和本机模拟模型复跑 `TestWebHostRoundTrip`。Chromium 在独立目录中新建两条会话，只追问第一条，重开浏览器后恢复原会话和上次使用的模型。按原生 ID 分别读回两轮和一轮。

另对已有会话做只读检查。分页列表保留普通会话、子会话、空白会话和待升级会话。列表摘要缺少模型时，打开有记录的会话可以补全模型和推理强度。按父子关系读取后，部分子会话仍返回 `subagent/catalog-diagnostic`，DSH 无法核实其信息。这些会话仍在列表中，未对原生记录执行迁移或修复。

同日在独立数据目录复测首轮模型显示。使用 Chromium、DSH `0.2.2-rc.1` 和本机模拟模型，新建会话并发出首条消息后，在刷新或切换会话之前已自动显示上次使用的模型。DSH `0.2.2-rc.1` 和 `0.2.2-rc.5` 均通过带有模型序号校验的 `TestWebHostRoundTrip`。
