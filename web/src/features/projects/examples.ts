// Local, read-only transcripts for the disconnected page. No API calls.
import type { Session } from "@/api/types"

export interface Example extends Session {
  time: string
  question: string
  answer: string
}

export const examples = (
  [
    {
      cwd: "~/Projects/SessionHub",
      agent: "codex",
      title: "断线重连与消息去重",
      time: "14:32",
      question: "在 DSH 里断线重试，怎么避免同一个问题被提交两次？",
      answer: `让首次发送和重试共用**同一个请求 ID**。在第一次发送前生成 \`requestId\`，把它和消息正文一起保存下来，重试时直接复用。

\`\`\`typescript
const message = {
  text: "继续昨天的分析",
  requestId: crypto.randomUUID(),
}

const send = () => sendMessage(id, message)
\`\`\`

如果回复在途中丢失，再次调用 \`send()\` 就能取回原回复，历史里只留**一轮问答**。想换个问法或开始下一轮时，再生成一个新的 ID。`,
    },
    {
      cwd: "~/Projects/SessionHub",
      agent: "dsh",
      title: "整理 Windows 验收步骤",
      time: "11:06",
      question: "怎么确认代理把消息写回了正确的会话？",
      answer:
        "先准备两条有不同标记的测试会话，记下它们的 ID。\n\n1. 在网页打开第一条会话，确认能看到原来的标记。\n2. 发送一条新的追问，等回复完成。\n3. 回到原应用，检查第一条会话只新增了一轮，另一条保持不变。",
    },
    {
      cwd: "~/Projects/SessionHub",
      agent: "codex",
      title: "会话历史分页",
      time: "昨天",
      question: "向上加载旧消息时，怎么让正在看的内容保持原位？",
      answer:
        "先记录滚动区域之前的高度。把更早的消息插入列表顶部后，将新增的高度加到滚动距离上。\n\n```javascript\nconst before = log.scrollHeight\nlog.prepend(olderMessages)\nlog.scrollTop += log.scrollHeight - before\n```",
    },
    {
      cwd: "~/Projects/atlas-web",
      agent: "codex",
      title: "深色模式配色调整",
      time: "昨天",
      question: "深色模式下的代码块和背景融在一起了，怎么调整？",
      answer:
        "试试给代码块单独设置底色，再加一条低对比度边框。\n\n```css\npre {\n  background: #171922;\n  border: 1px solid #323544;\n}\n```",
    },
    {
      cwd: "~/Projects/atlas-web",
      agent: "dsh",
      title: "移动端布局适配",
      time: "周三",
      question: "小屏幕上还需要常驻侧边栏吗？",
      answer:
        "手机上可以让对话占满屏幕。点左上角的菜单展开会话列表，选中会话后自动收起，再把输入框放在键盘上方。",
    },
    {
      cwd: "~/Projects/atlas-web",
      agent: "codex",
      title: "搜索框快捷键",
      time: "周二",
      question: "会话多的时候，能不能用键盘快速找到项目？",
      answer:
        "可以。按 **Ctrl + K** 或 **⌘ + K** 聚焦搜索框，然后输入项目名或会话标题。按 **Esc** 可以退出搜索。",
    },
    {
      cwd: "~/Projects/data-pipeline",
      agent: "dsh",
      title: "日志解析与清洗",
      time: "周一",
      question: "如何处理日志文件里偶发的空行？",
      answer:
        "在逐行读取时，先用 `trim()` 去掉两端空白。跳过空行后再解析 JSON，这样可以保留原始行号用于定位异常。",
    },
    {
      cwd: "~/Projects/data-pipeline",
      agent: "codex",
      title: "优化批量导入性能",
      time: "上周",
      question: "导入大文件时内存占用很高，先查哪里？",
      answer:
        "先看读取和写入是否都是分批进行的。如果文件按行读取，但写入前要把所有行放进数组，内存用量依然会随文件大小增长。",
    },
  ] satisfies Omit<Example, "id">[]
).map((entry, i) => ({ ...entry, id: "example-" + i }))
