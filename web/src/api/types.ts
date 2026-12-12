export type Agent = "codex" | "dsh"
export type Cursor = string | null | undefined

export interface Project {
  id: string
  agent: Agent
  cwd: string
  name: string
}

export interface Model {
  model?: string
  reasoningEffort?: string
}

export interface RecordedModel extends Model {
  modelProvider?: string
  modelSeq?: number
}

export interface Session extends RecordedModel {
  id: string
  agent: Agent
  readOnly?: boolean
  requiresMigration?: boolean
  blank?: boolean
  cwd: string
  title: string
  originalCwd?: string
  updatedAt?: number
  // Present only for an unsent project selection.
  projectId?: string
}

export interface SessionPage {
  sessions: Session[]
  nextCursor?: Cursor
}

export interface MessageItem {
  type: string
  text?: string
  content?: { type: string; text?: string }[]
  requestId?: string
  clientId?: string
}

export interface Turn {
  id?: string
  status?: string
  completedAt?: number | null
  error?: { message?: string } | null
  errorCode?: string
  items?: MessageItem[]
}

export interface HistoryPage extends RecordedModel {
  sessionId: string
  turns: Turn[]
  nextCursor?: Cursor
}

export interface SendInput {
  text: string
  requestId?: string
}

export interface ReplyEvent extends Model {
  type?: string
  sessionId?: string
  cwd?: string
  turnId?: string
  requestId?: string
  message?: string
  errorCode?: string
  method?: string
  params?: { threadId?: string; turnId?: string; turn?: Turn; item?: MessageItem; delta?: string }
}
