import { useReducer } from "react"
import type { ImageUploadProgress } from "@/api/client"
import { useWorkspace } from "@/app/context"
import type { Activity } from "@/api/types"
import type { LiveEvent } from "./delivery"

interface Live {
  prompt: string
  images?: readonly string[]
  upload?: ImageUploadProgress
  answer: string
  activities?: Activity[]
  accepted: boolean
}
function reducer(state: Live | null, event: LiveEvent): Live | null {
  switch (event.type) {
    case "start":
      return { prompt: event.prompt, images: event.images, answer: "", accepted: false }
    case "upload":
      return state && { ...state, upload: event.progress }
    case "activity":
      return state && { ...state, activities: event.activities }
    case "accepted":
      return state && { ...state, accepted: true, upload: undefined }
    case "delta":
      return state && { ...state, answer: event.answer, upload: undefined }
    case "end":
      return null
  }
}

// The POST originates from the submit event only. React remounts and query
// invalidations cannot repeat it. Only this subtree observes transient deltas.
export function useStream() {
  const workspace = useWorkspace()
  const [live, dispatch] = useReducer(reducer, null)
  return { live, send: () => workspace.submit(dispatch) }
}
