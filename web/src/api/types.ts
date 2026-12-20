export type RunStatus = "running" | "approval" | "waiting" | "queued" | "failed" | "stopped" | "idle"

export interface Activity {
  id: string
  kind: "command" | "file" | "tool" | "search"
  label: string
  status: "running" | "completed" | "failed" | "stopped"
  durationMs?: number
}

export type Agent = "codex" | "dsh"
export type Cursor = string | null | undefined

export interface ProxyStatus {
  recovery?: boolean
  activity?: boolean
  approvals?: boolean
  proxyId: string
  name: string
  agent: Agent
  online: boolean
  error?: string
}

// Only the unified backend adds source metadata. Route IDs stay opaque.
export interface Source {
  proxyId?: string
  proxyName?: string
  nativeId?: string
}

export interface Project extends Source {
  id: string
  agent: Agent
  cwd: string
  name: string
  independent?: boolean
  fromHistory?: boolean
}

export interface Model {
  model?: string
  reasoningEffort?: string
}

export interface RecordedModel extends Model {
  modelProvider?: string
  modelSeq?: number
}

export interface Session extends Source, RecordedModel {
  runStatus?: RunStatus
  id: string
  agent: Agent
  readOnly?: boolean
  requiresMigration?: boolean
  blank?: boolean
  cwd: string
  title: string
  originalCwd?: string
  updatedAt?: number
  independent?: boolean
  historyProjectId?: string
  // Present only for an unsent project selection.
  projectId?: string
  fromHistory?: boolean
}

export interface SessionPage {
  sessions: Session[]
  nextCursor?: Cursor
  proxies?: ProxyStatus[]
}

export interface ProjectPage {
  recovery?: boolean
  activity?: boolean
  approvals?: boolean
  projects: Project[]
  assistants?: Project[]
  proxies?: ProxyStatus[]
}

export interface MessageItem {
  type: string
  text?: string
  content?: { type: string; text?: string; url?: string }[]
  requestId?: string
  clientId?: string
}

export interface ImagePage {
  cursor?: Cursor
  limit?: number
  anchor: string
  layout: string
}

export interface OutputFile {
  targets?: string[]
  id: string
  name: string
  size: number
  kind: "markdown" | "pdf" | "code" | "text"
}

export interface Turn {
  activities?: Activity[]
  files?: OutputFile[]
  imagePage?: ImagePage
  localStop?: boolean
  id?: string
  status?: string
  completedAt?: number | null
  error?: { message?: string } | null
  errorCode?: string
  items?: MessageItem[]
}

export interface HistoryPage extends RecordedModel {
  runningForMs?: number
  sessionId: string
  turns: Turn[]
  nextCursor?: Cursor
}

export interface SendInput {
  text: string
  requestId?: string
}

export type StopInput = { stopToken: string } & ({ turnId: string } | { requestId: string })

export type ApprovalDecision = "accept" | "decline" | "turn"

export interface Approval {
  kind: "file" | "command" | "permissions"
  title: string
  detail: string
  cwd: string
  reason: string
  allowTurn: boolean
  timeoutSeconds: number
}

export interface ApprovalRequest {
  sessionId: string
  approvalToken: string
  approval: Approval
  allowOnce: boolean
  expiresAt: number
  turnId?: string
  requestId?: string
}

export interface ReplyEvent extends Model, Source {
  activity?: Activity
  approvalToken?: string
  approval?: Approval
  stopToken?: string
  type?: string
  sessionId?: string
  cwd?: string
  independent?: boolean
  turnId?: string
  requestId?: string
  message?: string
  errorCode?: string
  method?: string
  params?: { threadId?: string; turnId?: string; turn?: Turn; item?: MessageItem; delta?: string }
}
