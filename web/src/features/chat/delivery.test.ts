// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest"
import type { Project, ReplyEvent } from "@/api/types"
import { projectDraft } from "@/features/sessions/catalog"
import { Repository } from "@/features/sessions/repository"
import { sendMessage } from "./delivery"
import { Outbox } from "./outbox"

const assistant: Project = { id: "independent", name: "DSH", agent: "dsh", cwd: "", independent: true }
const project: Project = {
  id: "history-id",
  name: "work",
  agent: "dsh",
  cwd: "/work",
  fromHistory: true,
}
const created: ReplyEvent = {
  type: "session.created",
  sessionId: "new",
  requestId: "first",
  cwd: "/home/me/.sessionhub/dsh/new",
  independent: true,
}

afterEach(() => vi.unstubAllGlobals())

async function submit(target: Project, result: ReplyEvent | number, code?: string) {
  const session = projectDraft(target)
  const repo = new Repository()
  const outbox = new Outbox()
  const response =
    typeof result === "number" ? Response.json({ code }, { status: result }) : Response.json(result)
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response))
  const message = await sendMessage(
    { session, text: "你好", repo, outbox, signal: new AbortController().signal },
    () => {},
    () => {},
  )
  return {
    message,
    draft: outbox.draft(session.id),
    retry: outbox.draft("new")?.retry,
    session: repo.listing.sessions[0],
  }
}

it("moves a DSH retry to the created session even if the stream ends before turn.accepted", async () => {
  const result = await submit(assistant, created)
  expect(result.draft).toBeUndefined()
  expect(result.session).toMatchObject({ independent: true, cwd: created.cwd, id: "new" })
  expect(result.retry).toEqual({ requestId: "first", text: "你好" })
})

it.each([
  [assistant, { ...created, independent: false }],
  [assistant, { ...created, cwd: "" }],
  [assistant, { ...created, proxyId: "other" }],
  [project, { ...created, cwd: project.cwd }],
  [project, { ...created, independent: false }],
] as const)("keeps creation blocked when the receipt contradicts the target", async (target, event) => {
  const result = await submit(target, event)
  expect(result.session).toBeUndefined()
  expect(result.draft).toEqual({ text: "你好", uncertain: { kind: "creation" } })
})

it.each([404, 409])(
  "reports standalone creation errors without referring to configured projects (%i)",
  async (status) => {
    const result = await submit(assistant, status)
    expect(result.message).toMatch(/助手|独立工作目录/)
    expect(result.message).not.toContain("项目")
    expect(result.draft?.text).toBe("你好")
    expect(result.draft?.uncertain).toBeUndefined()
  },
)

it.each([502, 504])(
  "distinguishes failed history checks from lost creation replies (%i)",
  async (status) => {
    const check = await submit(project, status, "history_check_failed")
    expect(check.message).toContain("历史项目")
    expect(check.draft?.text).toBe("你好")
    expect(check.draft?.uncertain).toBeUndefined()
    for (const lost of [
      await submit(project, status),
      await submit(assistant, status, "history_check_failed"),
    ]) {
      expect(lost.draft?.uncertain?.kind).toBe("creation")
    }
  },
)
