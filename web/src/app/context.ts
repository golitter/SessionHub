import { createContext, useContext } from "react"
import { skipToken, useQuery } from "@tanstack/react-query"
import { useStore } from "zustand"
import type { Workspace } from "@/stores/workspace"
import type { Project, Session } from "@/api/types"
import { emptyListing, type Listing } from "@/features/sessions/catalog"
import { emptyTimeline, type Timeline } from "@/features/chat/timeline"

export const WorkspaceContext = createContext<Workspace | null>(null)
export function useWorkspace() {
  const workspace = useContext(WorkspaceContext)
  if (!workspace) throw new Error("缺少会话工作区")
  return workspace
}

export function useView<T>(select: (state: ReturnType<Workspace["store"]["getState"]>) => T) {
  return useStore(useWorkspace().store, select)
}

// Reads are coordinated by the foreground scheduler. Observers must not
// independently refetch on mount or on focus.
const noProjects: Project[] = []
export function useProjects() {
  const { api } = useWorkspace().repo
  return useQuery<Project[]>({ queryKey: api.projectsKey, queryFn: skipToken }).data ?? noProjects
}
export function useListing() {
  const { api } = useWorkspace().repo
  return useQuery<Listing>({ queryKey: api.sessionsKey, queryFn: skipToken }).data ?? emptyListing
}
export function useTimeline(current?: Session) {
  const { api } = useWorkspace().repo
  return (
    useQuery<Timeline>({ queryKey: api.historyKey(current), queryFn: skipToken }).data ?? emptyTimeline
  )
}

export const lan = location.protocol === "http:" && !window.isSecureContext
export const proxyName = lan ? "局域网代理" : "本机代理"
export const logo = import.meta.env.BASE_URL + "logo.svg"
