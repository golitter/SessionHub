package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http/httptest"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

type imageAdapter struct {
	stubSessions
	sent []session.Image
}

func (a *imageAdapter) SendSessionMessage(ctx context.Context, id, text string, emit func(session.Event) error) error {
	a.sent = append(a.sent, session.Images(ctx)...)
	return emit(session.Event{Type: "turn.accepted", SessionID: id})
}

func TestImageChunksScopedAndSingleUse(t *testing.T) {
	adapter := new(imageAdapter)
	h := NewHandler(adapter, "test-token")
	post := func(path string, body any, status int) imageChunk {
		t.Helper()
		data, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "/api/v1/"+path, bytes.NewReader(data))
		r.Header = messageRequest().Header
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d, %.100s", path, w.Code, w.Body.String())
		}
		var result imageChunk
		if status == 200 && path == "sessions/a/images" {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	value := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	part := post("sessions/a/images", imageChunk{Data: value[:40]}, 200)
	if part.Offset != 40 || part.ID == "" {
		t.Fatal(part)
	}
	part.Data = value[40:]
	post("projects/a/images", part, 400)
	post("sessions/b/images", part, 400)
	post("sessions/a/images", part, 200)
	post("sessions/a/images", part, 400)
	msg := map[string]any{"imageIds": []string{part.ID}}
	post("sessions/b/messages", msg, 400)
	post("sessions/a/queue", msg, 400)
	post("sessions/a/messages", msg, 200)
	post("sessions/a/messages", msg, 400)
	if len(adapter.sent) != 1 || adapter.sent[0].DataURL != value {
		t.Fatal("incorrect delivery")
	}
}

func TestImageUploadExpiredAndCorrupt(t *testing.T) {
	var store imageStore
	id, _, err := store.append("sessions/a", imageChunk{Data: "data:image/png;base64,AAAA"})
	if err != nil {
		t.Fatal(err)
	}
	store.uploads[id].expires = time.Now().Add(-time.Second)
	if _, err := store.take("sessions/a", []string{id}); err == nil {
		t.Fatal("accepted expired upload")
	}
	store.drop(id)
	if store.bytes != 0 {
		t.Fatal(store.bytes)
	}
	for _, s := range []string{"file:///private", "http://remote", "data:image/png;base64,AAAA", "data:image/svg+xml;base64,AAA="} {
		if session.ValidateImages([]session.Image{{DataURL: s}}) == nil {
			t.Fatal("accepted invalid image")
		}
	}
}

func TestSmallMobileChunks(t *testing.T) {
	var store imageStore
	value := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(make([]byte, session.MaxImageBytes))
	var p imageChunk
	for p.Offset < len(value) {
		p.Data = value[p.Offset:min(p.Offset+64<<10, len(value))]
		var err error
		p.ID, p.Offset, err = store.append("projects/a", p)
		if err != nil {
			t.Fatal(err)
		}
	}
	imgs, err := store.take("projects/a", []string{p.ID})
	if err != nil || len(imgs) != 1 || imgs[0].DataURL != value {
		t.Fatal("incorrect image assembly")
	}
}
