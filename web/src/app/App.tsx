import { useEffect, useState } from "react"
import { HashRouter, Route, Routes } from "react-router"
import { QueryClientProvider } from "@tanstack/react-query"
import { useStore } from "zustand"
import { LoginPage } from "@/features/auth/LoginPage"
import { Workspace } from "@/stores/workspace"
import { WorkspaceContext } from "./context"

import Dashboard from "./Dashboard"

function WorkspacePage({ workspace }: { workspace: Workspace }) {
  const connected = useStore(workspace.login.store, (s) => s.connected)
  useEffect(() => {
    if (!workspace.preview) return workspace.login.mountPrivatePage()
  }, [workspace])
  return (
    <QueryClientProvider client={workspace.repo.api.cache}>
      <WorkspaceContext value={workspace}>
        {!workspace.preview && <LoginPage />}
        {(workspace.preview || connected) && <Dashboard />}
      </WorkspaceContext>
    </QueryClientProvider>
  )
}

function ExamplesPage() {
  const [preview] = useState(() => new Workspace(true))
  return <WorkspacePage workspace={preview} />
}

export function App() {
  // Keep drafts and the cross-tab logout listener alive while browsing examples.
  const [workspace] = useState(() => new Workspace())
  useEffect(() => workspace.mount(), [workspace])
  return (
    <HashRouter useTransitions={false}>
      <Routes>
        <Route path="/examples" element={<ExamplesPage />} />
        <Route path="*" element={<WorkspacePage workspace={workspace} />} />
      </Routes>
    </HashRouter>
  )
}
