import type { Agent } from "@/api/types"
import codex from "@/assets/codex.png"
import dsh from "@/assets/dsh.svg"
import { cn } from "@/lib/utils"

const logos = { codex, dsh }

// The adjacent label names the assistant. DSH uses the same whale in white on dark surfaces.
export function AgentLogo({ agent, className }: { agent: Agent; className?: string }) {
  return (
    <img
      src={logos[agent]}
      alt=""
      width={20}
      height={20}
      draggable={false}
      className={cn("block shrink-0", agent === "dsh" && "dark:invert", className)}
    />
  )
}
