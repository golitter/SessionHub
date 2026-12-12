import { useEffect, useState } from "react"
import { HashRouter, Route, Routes } from "react-router"
import { QueryClientProvider } from "@tanstack/react-query"
import { useStore } from "zustand"
import { LoginPage } from "@/features/auth/LoginPage"
import { Workspace } from "@/stores/workspace"
import { WorkspaceContext } from "./context"

import Dashboard from "./Dashboard"

function WorkspacePage({ preview = false }: { preview?: boolean }) {
  const [workspace] = useState(() => new Workspace(preview))
  const connected = useStore(workspace.login.store, (s) => s.connected)
  useEffect(() => workspace.mount(), [workspace])
  return (
    <QueryClientProvider client={workspace.repo.api.cache}>
      <WorkspaceContext value={workspace}>
        {!preview && <LoginPage />}
        {(preview || connected) && <Dashboard />}
      </WorkspaceContext>
    </QueryClientProvider>
  )
}

export function App() {
  return (
    <HashRouter useTransitions={false}>
      <Routes>
        <Route path="/examples" element={<WorkspacePage key="preview" preview />} />
        <Route path="*" element={<WorkspacePage key="private" />} />
      </Routes>
    </HashRouter>
  )
}
