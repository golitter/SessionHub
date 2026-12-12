import { fileURLToPath } from "node:url"
import { defineConfig } from "vitest/config"
import react from "@vitejs/plugin-react"
import tailwindcss from "@tailwindcss/vite"

function devProxy() {
  const port = Number(process.env.SESSIONHUB_DEV_PORT || 3213)
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error("SESSIONHUB_DEV_PORT must be a valid port")
  }
  // Keep the browser's original Host and Origin for the Go cookie checks.
  return { "/api/v1/": { target: "http://127.0.0.1:" + port, changeOrigin: false } }
}

export default defineConfig(({ command }) => {
  return {
    plugins: [react(), tailwindcss()],
    resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
    base: command === "build" ? "/web/" : "/",
    build: { outDir: "static/dist", assetsInlineLimit: 0, license: { fileName: "licenses.md" } },
    server: {
      host: "127.0.0.1",
      proxy: command === "serve" ? devProxy() : undefined,
    },
    test: { include: ["src/**/*.test.{ts,tsx}"], environment: "jsdom" },
  }
})
