# SessionHub

Manage conversations across AI assistants and coding agents.

**项目仍在设计阶段。** 首版计划接入 Codex 和 Claude Code，后续考虑 Doubao CLI 和 CodeBuddy Code。详见[功能规划](docs/TODOs.md)。

## 计划中的使用场景

昨天你用 Claude Code 复现了一个问题，今天想接着修，却想不起是哪条会话。你可以在 SessionHub 里这样接着聊。

> 继续查昨天那个 bug，断线重连后同一条消息会出现两次。

Auto 根据当前仓库和聊天记录找到昨天的 Claude Code 会话，把这句话发过去。接下来再说“重跑那条失败的测试”，就会沿用同一条会话的上下文。

> 把这个问题交给 Codex 修，带上复现步骤和失败的测试。

Codex 接手修复。你还可以留在 Codex 里问“昨天断线多久才复现？”，SessionHub 会引用 Claude Code 会话里的原消息作答。
