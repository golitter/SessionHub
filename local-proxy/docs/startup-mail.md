# 配置 SessionHub 启动邮件

启用后，每次 `serve` 成功监听所有指定地址，代理都会在后台核对账号并尝试发送一封启动通知。邮件里有实际网址和一次性登录码。代理不会把主令牌写入邮件。`list`、`history`、`send` 和监听失败的启动都不会发信。多个代理进程分别发送通知，登录码只能在对应进程上兑换。

## 选择发件账号

使用运行代理的系统用户，安装[腾讯 Agently Mail](https://github.com/Tencent/AgentlyMail) 的 `agently-cli`。如果定时任务已用该用户发信，先核对任务使用的工作区和程序路径。默认工作区的登录状态可能不同。

在 Linux 任意目录运行以下命令，把 `monitor` 换成实际工作区名。命令只查询账号。

```sh
command -v agently-cli
AGENTLY_WORKSPACE=monitor agently-cli +me
```

在返回的 `data.aliases` 中找到 `is_primary` 为 `true` 的邮箱。地址正确时可以复用现有授权。若查询失败，先确认系统用户、工作区、可执行文件和网络，再按发件工具的提示处理授权。

## 写入用户配置

代理按下列顺序选择配置。更改配置只影响下次启动。

| 设置 | 行为 |
| --- | --- |
| `SESSIONHUB_MAIL_CONFIG=off` | 禁用本次通知和登录码兑换。 |
| `SESSIONHUB_MAIL_CONFIG` 为绝对路径 | 只读取指定文件。相对路径、文件缺失或配置无效时，在终端提示并跳过发信。 |
| 未设置或值为空 | 从系统用户配置目录读取 `sessionhub/startup-mail.json`。文件不存在时默认关闭。 |

Linux 默认路径为 `~/.config/sessionhub/startup-mail.json`。设置了 `XDG_CONFIG_HOME` 时，用该目录替代 `~/.config`。Windows 路径为 `%AppData%\sessionhub\startup-mail.json`。

在用户配置目录下创建 `sessionhub/startup-mail.json`，建议将文件权限设为仅当前用户可读写。文件中只放一个 JSON 对象。以下是示例，使用前替换收发地址和工作区名。

```json
{
  "from": "sender@agent.qq.com",
  "to": "owner@example.com",
  "workspace": "monitor"
}
```

| 字段 | 是否必填 | 要求 |
| --- | --- | --- |
| `from` | 是 | 填主发件邮箱地址。代理每次提交前都会核对，比较时忽略大小写。 |
| `to` | 是 | 填本人接收通知的单个邮箱地址。两个地址均只填邮箱，不带显示名称，也不能以 `-` 开头。 |
| `workspace` | 否 | 账号核对和发件命令都使用这个 `AGENTLY_WORKSPACE`。省略或留空时沿用启动环境。名称不能是 `.` 或 `..`，也不能包含正斜杠、反斜杠、空格、制表符或换行。 |
| `cli` | 否 | `agently-cli` 可执行文件的绝对路径。省略时从 `PATH` 查找。在 Windows 上建议指定原生 `agently-cli.exe`。 |

配置使用不超过 64 KiB 的普通文件。只接受表中的小写字段且每个字段最多出现一次，值必须是字符串。重复填写收件人等配置错误会跳过发信，服务仍可使用。授权凭据由 Agently 管理。不要把个人配置、密钥文件、令牌或邮件正文提交到代码仓库。

## 启动并登录

1. 在仓库根目录按 [README 的启动示例](../../README.md#在可信局域网中访问)运行代理。需要在手机上打开时，指定代理电脑的私有 IP。默认回环地址只能在同一台电脑使用。
2. 核对邮件网址与终端。启用 `-lan` 时使用 `SessionHub LAN at` 的地址，否则使用 `SessionHub listening at` 的地址。指定端口 `0` 时，邮件使用系统分配的实际端口。
3. 在独立登录页输入邮件里的登录码。登录码从启动起 **10 分钟内只能兑换一次**，两个入口共用一次机会。代理会设置独立的 HttpOnly Cookie，自兑换起有效 **1 小时**。同一浏览器重新打开该地址或刷新网页会恢复登录。登录后可以续聊，也可以[新建独立会话或在原项目另开会话](../../README.md#独立会话和项目会话)。HTTP 未加密，只在可信局域网中使用。
4. 若首次加载列表失败，点“重试加载”。网页会复用已建立的登录。兑换响应丢失时，重试会先检查当前登录。如果登录码已使用且浏览器未保存 Cookie，请改用主令牌。
5. 点“断开连接”会清除本页草稿，并请求代理撤销当前浏览器登录。网络异常时按“重试退出”确认，避免其他人使用仍有效的登录。断开后请用主令牌重新连接。整页刷新不会注销，但会清除本页草稿和重试记录。

主令牌默认在启动终端的 `SessionHub bearer token` 后显示。设置了非空的 `SESSIONHUB_TOKEN` 时，代理沿用该值且不打印。主令牌在网页登录后，浏览器登录有效 7 天。进程重启后，旧邮件登录码、临时令牌和浏览器登录都失效。

## 终端提示与排查

| 看到的现象 | 处理方式 |
| --- | --- |
| 没有启动邮件提示 | 先检查配置文件是否位于代理用户的目录、是否设置了 `off`，以及实际运行的程序是否已更新。 |
| `startup email skipped` | 检查 JSON、字段名、文件路径及可执行文件位置。 |
| `cannot verify the Agently account` 或 `primary sender does not match` | 用同一工作区和程序执行 `+me`，确认主地址与 `from` 一致。代理不会切换到其他账号发信。 |
| `startup email failed` | 代理继续服务，并撤销本次登录码及已兑换的临时令牌。账号核对和邮件提交共用 30 秒。若发件工具仍要求确认或没有明确的入队回执，代理不会自动重发，请使用主令牌。 |
| `startup email accepted by provider` | 发件工具确认邮件已入队。实际投递以收件箱为准，可核对 `to` 和垃圾邮件目录。 |
| 邮件已收到但无法登录 | 核对地址、端口、启动时间以及是否已在其他标签页使用过登录码。收件延迟不会延长有效期。 |

如果只想验证本机启动，在 Linux 仓库根目录执行下列命令。它会禁用发信、选择空闲端口并仅监听回环地址。验证后按 `Ctrl + C` 停止该测试进程。

```sh
SESSIONHUB_MAIL_CONFIG=off go run ./local-proxy/cmd/sessionhub serve -listen 127.0.0.1:0
```

自动测试和真实投递的验收条件见[网页与局域网验收](../../docs/testing/web-session-roundtrip.md)。实现见[启动逻辑](../cmd/sessionhub/main.go)、[Agently 调用](../startupmail/mail.go)、[浏览器登录](../internal/httpapi/browser.go)和[登录码兑换](../internal/httpapi/mail_login.go)。
