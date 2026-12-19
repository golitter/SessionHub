# SessionHub

在手机或电脑浏览器里接着聊 **Codex 和 DSH**。按项目找到之前的对话，发一张截图继续追问，回复会写回原会话。

![SessionHub 示例界面，左侧按项目列出会话，右侧展示 Codex 回复和代码块](docs/assets/sessionhub.png)

## 快速开始

已有带网页的可执行文件？运行 `sessionhub serve` 即可。从源码启动需要 Go 1.22+、Node.js 24+ 和 pnpm 11，在仓库根目录运行以下命令。

```sh
pnpm --dir web install --frozen-lockfile
pnpm --dir web build
go run ./local-proxy/cmd/sessionhub serve -project .
```

打开 [本机网页](http://127.0.0.1:3210/)，点**浏览示例**即可体验上图。要连接真实会话，请先在本机配置好对应的助手，再用终端显示的访问令牌登录。默认连接 Codex。使用 DSH 时，在启动命令末尾加 `-agent dsh`。

- **继续对话**　点击侧栏里的会话标题，输入消息或上传图片。
- **查看文件**　在助手回复下[预览或下载](docs/guides/usage.md#查看助手回复中的文件) Markdown、PDF 和代码。
- **在项目里新建**　点击项目名右侧的「＋」，沿用该项目目录。
- **单独聊一件事**　点击「新建会话」，发送首条消息时创建独立目录。

## 连接方式

```mermaid
flowchart LR
    Web[浏览器] -->|单机直连| A[本机代理] --> Local["Codex 或 DSH"]
    Web -->|多机接入| Hub[统一后端]
    Hub --> B[代理 A] --> C[Codex]
    Hub --> D[代理 B] --> DSH
```

默认仅本机可访问。用手机访问请先配置[可信局域网](docs/guides/usage.md#在可信局域网中访问)，管理多台机器请看[统一后端部署](docs/guides/usage.md#从一个网页连接多台代理)。

[使用指南](docs/guides/usage.md) · [启动邮件](local-proxy/docs/startup-mail.md) · [HTTP 接口](docs/reference/session-api.md) · [测试与验收](docs/testing/web-session-roundtrip.md) · [功能规划](docs/TODOs.md)
