package dsh

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// DSH normalizes images before storage. Keep an identity for the original
// input in its optional display name so a retry can verify every attachment
// without downloading images or depending on the normalized bytes.
func imageName(img session.Image) string {
	return fmt.Sprintf("sessionhub-%x", sha256.Sum256([]byte(img.DataURL)))
}

func promptContent(ctx context.Context, text string) []map[string]string {
	parts := []map[string]string{{"type": "text", "text": text}}
	for _, img := range session.Images(ctx) {
		// The HTTP boundary has validated the data URL and image contents.
		media, data, _ := strings.Cut(strings.TrimPrefix(img.DataURL, "data:"), ";base64,")
		parts = append(parts, map[string]string{"type": "image", "mediaType": media, "data": data, "name": imageName(img)})
	}
	return parts
}

// The native attachment route trusts its caller to supply only references
// from the current session. Never accept a path, ID or URL from the browser.
type imageRef struct {
	ID     string `json:"attachmentId"`
	Media  string `json:"mediaType"`
	Bytes  int    `json:"bytes"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Name   string `json:"name,omitempty"`
}

func (m message) userContent() []block {
	parts := []block{{Type: "text", Text: m.text()}}
	for _, b := range m.Content {
		if b.Type == "image" {
			var ref imageRef
			if json.Unmarshal(b.Attachment, &ref) != nil {
				ref = imageRef{}
			}
			parts = append(parts, block{Type: "image", ref: &ref})
		}
	}
	return parts
}

func matchesPrompt(ctx context.Context, parts []block, text string) bool {
	images := session.Images(ctx)
	if len(parts) != 1+len(images) || parts[0].Text != text {
		return false
	}
	for i, img := range images {
		if ref := parts[i+1].ref; ref == nil || ref.Name != imageName(img) {
			return false
		}
	}
	return true
}

// Load only the returned page, newest turns first. A missing, oversized or
// invalid native attachment leaves a placeholder and preserves the text.
type imageBudget struct {
	bytes   int
	reads   int
	elapsed time.Duration
}

func (a *Adapter) resolveImages(ctx context.Context, id string, t turn, budget *imageBudget) {
	for _, it := range t.Items {
		for i, part := range it.Content {
			ref := part.ref
			if ref == nil || ref.ID == "" || ref.Bytes <= 0 || ref.Bytes > session.MaxImageBytes ||
				(ref.Media != "image/png" && ref.Media != "image/jpeg" && ref.Media != "image/webp") ||
				budget.bytes+ref.Bytes > 8<<20 || budget.reads >= 64 || budget.elapsed >= 3*time.Second {
				continue
			}
			started := time.Now()
			lookup, cancel := context.WithTimeout(ctx, 3*time.Second-budget.elapsed)
			budget.reads++
			budget.bytes += ref.Bytes
			it.Content[i].URL = a.imageURL(lookup, id, *ref)
			cancel()
			budget.elapsed += time.Since(started)
		}
	}
}

func (a *Adapter) imageURL(ctx context.Context, id string, ref imageRef) string {
	var reply struct {
		Attachment imageRef `json:"attachment"`
		Data       string   `json:"data"`
	}
	if err := a.call(ctx, "session/attachment", map[string]any{"sessionId": id, "attachment": ref}, &reply); err != nil ||
		reply.Attachment != ref || base64.RawStdEncoding.DecodedLen(len(strings.TrimRight(reply.Data, "="))) != ref.Bytes {
		return ""
	}
	url := "data:" + ref.Media + ";base64," + reply.Data
	if session.ValidateImages([]session.Image{{DataURL: url}}) != nil {
		return ""
	}
	return url
}
