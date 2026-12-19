# 配置 SessionHub 启动邮件

每个启用发信的进程在启动成功后，都会在后台核对账号并尝试发送一封通知。邮件包含访问网址、实际端口和登录凭据，不含主令牌或代理连接令牌。统一后端可选择长期网页密钥或一次性登录码，直连代理使用一次性登录码。监听失败、代理重连以及 `list`、`history`、`send` 命令都不会触发发信。

| 使用方式 | 如何开启 | 邮件里的网址 |
| --- | --- | --- |
| [统一后端](../../docs/guides/usage.md#从一个网页连接多台代理) | 配好账号后，在 `sessionhub-server` 命令中加 `-startup-mail`。默认关闭。 | 终端 `SessionHub server` 后的地址。启用 TLS 时为 HTTPS。 |
| [直连代理](../../docs/guides/usage.md#在可信局域网中访问) | 配好账号后，`sessionhub serve` 会自动读取配置。 | 启用 `-lan` 时取 `SessionHub LAN at` 的地址，否则取 `SessionHub listening at` 的回环地址。 |

**使用统一网页时，建议只让后端发信。** 给每个本机代理的启动命令单独设置 `SESSIONHUB_MAIL_CONFIG=off`。后端进程保留正常的邮件配置。无论有几个助手接入，每次后端启动只会尝试发一封邮件。持有这封邮件的人可登录并访问后端管理的所有来源，请勿转发。

## 选择发件账号

使用运行发信进程的系统用户，安装[腾讯 Agently Mail](https://github.com/Tencent/AgentlyMail) 的 `agently-cli`。如果定时任务已用该用户发信，先核对任务使用的工作区和程序路径。默认工作区的登录状态可能不同。

在 Linux 任意目录运行以下命令，把 `monitor` 换成实际工作区名。命令只查询账号。

```sh
command -v agently-cli
AGENTLY_WORKSPACE=monitor agently-cli +me
```

在返回的 `data.aliases` 中找到 `is_primary` 为 `true` 的邮箱。地址正确时可以复用现有授权。若查询失败，先确认系统用户、工作区、可执行文件和网络，再按发件工具的提示处理授权。

## 写入用户配置

`sessionhub serve` 和加了 `-startup-mail` 的 `sessionhub-server` 按下表选择配置。更改配置只影响下次启动。

| 设置 | 行为 |
| --- | --- |
| `SESSIONHUB_MAIL_CONFIG=off` | 本次不发邮件，不生成一次性登录码。已配置的长期网页密钥仍可登录。 |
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
| `from` | 是 | 填主发件邮箱地址。每次提交前都会核对，比较时忽略大小写。 |
| `to` | 是 | 填本人接收通知的单个邮箱地址。两个地址均只填邮箱，不带显示名称，也不能以 `-` 开头。 |
| `workspace` | 否 | 账号核对和发件命令都使用这个 `AGENTLY_WORKSPACE`。省略或留空时沿用启动环境。名称不能是 `.` 或 `..`，也不能包含正斜杠、反斜杠、空格、制表符或换行。 |
| `cli` | 否 | `agently-cli` 可执行文件的绝对路径。省略时从 `PATH` 查找。在 Windows 上建议指定原生 `agently-cli.exe`。 |

配置使用不超过 64 KiB 的普通文件。只接受表中的小写字段且每个字段最多出现一次，值必须是字符串。重复填写收件人等配置错误会跳过发信，服务仍可使用。授权凭据由 Agently 管理。不要把个人配置、密钥文件、令牌或邮件正文提交到代码仓库。

## 统一后端的长期网页密钥

如需每次启动都收到同一把密钥，先按 [README 的多代理示例](../../docs/guides/usage.md#从一个网页连接多台代理)准备仅本人可访问的 `$HOME/sessionhub-demo` 目录。在 Linux 任意目录执行下面的 Python 3 命令一次。命令以 `0600` 权限创建普通文件，不打印密钥。如果文件已存在，命令会报 `FileExistsError` 并保留原文件。

```sh
python3 - <<'PY'
import os
import secrets
from pathlib import Path

os.umask(0o077)
with (Path.home() / "sessionhub-demo" / "mail.key").open("x", encoding="ascii") as key:
    key.write("SHK-" + secrets.token_hex(32) + "\n")
PY
```

在示例的后端启动命令末尾加 `-startup-mail -mail-key-file "$HOME/sessionhub-demo/mail.key"`。文件路径必须是绝对路径，Unix 下只允许当前用户访问。文件内容为 `SHK-` 加 32 个随机字节编码成的 64 个小写十六进制字符，须与主令牌及各代理连接令牌不同。[密钥文件校验](../../server/cmd/sessionhub-server/mail.go)失败会阻止后端启动。

- `-mail-key-file` 让统一后端接受长期网页密钥。它只能用来登录网页。单独使用此参数、关闭邮件或发信失败时，密钥仍有效。另加 `-startup-mail` 时，每次启动会尝试将网址与该密钥一同发出。
- **长期密钥不自动过期，旧邮件中的同一把密钥也能重新登录。** 如需更换，修改上面示例中的文件名，生成新的密钥文件，更新启动参数并重启后端。也可以更换原文件内容后重启。要停用长期密钥，移除 `-mail-key-file` 后重启。保留 `-startup-mail` 时将恢复发送一次性登录码。

## 启动并登录

1. 在仓库根目录按上表对应的示例启动服务。回环地址只能在同一台电脑使用。手机访问统一后端时，使用 `-listen` 指定局域网内可达的主机名或 IP 和端口，并用 `-tls-cert`、`-tls-key` 配置手机信任且与地址匹配的证书和配套私钥。手机直连代理时用 `-lan` 指定代理电脑的私有 IP。直连使用明文 HTTP，只适用于可信局域网。
2. 核对邮件网址与终端。统一后端保留 `-listen` 指定的主机名，使用域名证书时请填写对应的域名。指定端口 `0` 时，邮件使用系统分配的实际端口。
3. 在登录页粘贴邮件中的完整凭据。以 `SHK-` 开头的长期网页密钥填在“邮件密钥或网页令牌”框，可反复登录，每次签发独立的 **7 天** HttpOnly Cookie。以 `SHM-` 开头的一次性登录码从启动起 **10 分钟内只能兑换一次**，登录有效 **1 小时**。网页登录和 [HTTP 令牌兑换](../../docs/reference/session-api.md#登录与连接)共用一次兑换机会，直连代理的两个地址也共用这次机会。
4. 若首次加载列表失败，点“重试加载”。网页会复用已建立的登录。兑换响应丢失时，重试会先检查当前登录。如果一次性登录码已使用且浏览器未保存 Cookie，请改用主令牌。
5. 点“断开连接”会清除本页草稿，并请求服务撤销当前浏览器登录。网络异常时按“重试退出”确认，避免其他人使用仍有效的登录。断开后可用主令牌或长期网页密钥重新连接。整页刷新不会注销，但会清除本页草稿和重试记录。

统一后端必须设置 `SESSIONHUB_TOKEN` 作为主令牌。直连代理未设置该值时，默认在启动终端的 `SessionHub bearer token` 后显示生成的主令牌。显式设置非空值时均不打印。主令牌登录网页有效 7 天。提供网页的进程重启后，旧的一次性登录码、临时令牌和浏览器登录都失效。沿用同一密钥文件时，长期网页密钥仍可重新登录。

## 终端提示与排查

| 看到的现象 | 处理方式 |
| --- | --- |
| 没有启动邮件提示 | 确认实际运行的版本、发信进程所属用户的配置目录和环境。检查是否设置了 `off`，统一后端还需确认已加 `-startup-mail`。 |
| `startup email skipped` | 检查 JSON、字段名、文件路径及可执行文件位置。统一后端监听 `0.0.0.0` 或 `::` 时无法生成可访问的邮件网址，请指定具体 IP。 |
| `cannot verify the Agently account` 或 `primary sender does not match` | 用同一工作区和程序执行 `+me`，确认主地址与 `from` 一致。SessionHub 不会切换到其他账号发信。 |
| `startup email failed` | 服务继续运行，并撤销本次一次性登录码及已兑换的临时登录。账号核对和邮件提交共用 30 秒。若发件工具仍要求确认或没有明确的入队回执，SessionHub 不会自动重发。可用主令牌或已配置的长期网页密钥登录。 |
| `startup email accepted by provider` | 发件工具确认邮件已入队。实际投递以收件箱为准，可核对 `to` 和垃圾邮件目录。 |
| 邮件已收到但无法登录 | 核对地址、端口和完整的密钥前缀。`SHK-` 需确认当前后端仍使用同一密钥文件及内容。`SHM-` 需确认启动时间以及是否已在其他标签页用过。收件延迟不会延长有效期。 |

如果只想验证本机启动，在 Linux 仓库根目录执行下列命令。它会禁用发信、选择空闲端口并仅监听回环地址。验证后按 `Ctrl + C` 停止该测试进程。

```sh
SESSIONHUB_MAIL_CONFIG=off go run ./local-proxy/cmd/sessionhub serve -listen 127.0.0.1:0
```

自动测试和真实投递的验收条件见[网页与局域网验收](../../docs/testing/web-session-roundtrip.md)。实现见[统一后端启动逻辑](../../server/cmd/sessionhub-server/main.go)、[代理启动逻辑](../cmd/sessionhub/main.go)、[Agently 调用](../startupmail/mail.go)、[浏览器登录](../internal/httpapi/browser.go)和[登录码兑换](../internal/httpapi/mail_login.go)。
