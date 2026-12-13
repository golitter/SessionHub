import { afterEach, expect, it, vi } from "vitest"
import { createLogin } from "./login"

afterEach(() => vi.unstubAllGlobals())

function unified(mail: string) {
  return new Response(null, {
    headers: { "X-SessionHub-Mode": "unified", "X-SessionHub-Mail-Login": mail },
  })
}

it.each(["login", "logout", "leave"] as const)(
  "discards delayed mail hints after %s",
  async (action) => {
    let finish!: (response: Response) => void
    const delayed = new Promise<Response>((resolve) => (finish = resolve))
    const fetch = vi
      .fn<typeof window.fetch>()
      .mockResolvedValueOnce(unified("enabled"))
      .mockReturnValueOnce(delayed)
      .mockResolvedValueOnce(unified("enabled"))
    vi.stubGlobal("fetch", fetch)
    const login = createLogin({ enter: async () => {}, lock: vi.fn() })
    const leave = login.mountPrivatePage()
    await vi.waitFor(() => expect(login.store.getState().connected).toBe(true))
    login.expire()
    expect(fetch).toHaveBeenCalledTimes(2)
    if (action === "leave") leave()
    else await login.connect(action, action === "login" ? "web-token" : undefined)
    expect(fetch.mock.calls[1][1]?.signal?.aborted).toBe(true)
    const before = login.store.getState()
    finish(unified("persistent"))
    await delayed
    expect(login.store.getState()).toBe(before)
  },
)

it("does not probe direct proxies on login expiration", async () => {
  const fetch = vi.fn().mockResolvedValue(new Response())
  vi.stubGlobal("fetch", fetch)
  const login = createLogin({ enter: async () => {}, lock: vi.fn() })
  await login.connect("login", "test")
  login.expire()
  expect(fetch).toHaveBeenCalledTimes(1)
  expect(login.store.getState().error).toContain("登录已失效")
})
