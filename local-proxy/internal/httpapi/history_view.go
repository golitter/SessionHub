package httpapi

import (
	"encoding/json"
	"slices"

	"sessionhub/local-proxy/internal/session"
)

// A foreground tab checks the latest few turns frequently. Send the text
// and delivery markers it uses, without resending tool output or images.
// Leave the default native history representation intact for other clients.
type messageTurn struct {
	Activities  json.RawMessage `json:"activities,omitempty"`
	ID          string          `json:"id"`
	Status      string          `json:"status"`
	CompletedAt json.RawMessage `json:"completedAt,omitempty"`
	ErrorCode   string          `json:"errorCode,omitempty"`
	Error       *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Items []json.RawMessage `json:"items"`
}

type messageText struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	URL  string `json:"url,omitempty"`
}

type visibleMessage struct {
	Type      string        `json:"type"`
	Text      string        `json:"text,omitempty"`
	Content   []messageText `json:"content,omitempty"`
	ClientID  string        `json:"clientId,omitempty"`
	RequestID string        `json:"requestId,omitempty"`
}

func messageView(page session.HistoryPage, images bool, outputs *outputListing) (session.HistoryPage, error) {
	rawTurns := page.Turns
	page.Turns = make([]json.RawMessage, len(rawTurns))
	for i, raw := range rawTurns {
		var turn messageTurn
		if err := json.Unmarshal(raw, &turn); err != nil {
			return page, err
		}
		turn.Activities = compactActivities(turn.Activities, images)
		rawItems := turn.Items
		var files []outputFile
		turn.Items = make([]json.RawMessage, 0)
		for _, data := range rawItems {
			// Native tool records can have incompatible text/content shapes.
			var kind struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(data, &kind); err != nil {
				return page, err
			}
			if kind.Type != "userMessage" && (images || kind.Type != "agentMessage") {
				continue
			}
			var item visibleMessage
			if err := json.Unmarshal(data, &item); err != nil {
				return page, err
			}
			if item.Type == "agentMessage" {
				files = outputs.add(turn.ID, item.Text, files)
			}
			item.Content = slices.DeleteFunc(item.Content, func(c messageText) bool { return c.Type != "image" && (images || c.Type != "text") })
			if images {
				item.Text = ""
			}
			for j := range item.Content {
				if !images {
					item.Content[j].URL = ""
				} else {
					item.Content[j].Text = ""
				}
			}
			encoded, err := json.Marshal(item)
			if err != nil {
				return page, err
			}
			turn.Items = append(turn.Items, encoded)
		}
		// Ignore any native files field. Only proxy-verified handles can
		// enter the compact history consumed by the browser.
		encoded, err := json.Marshal(struct {
			messageTurn
			Files []outputFile `json:"files,omitempty"`
		}{turn, files})
		if err != nil {
			return page, err
		}
		page.Turns[i] = encoded
	}
	return page, nil
}
