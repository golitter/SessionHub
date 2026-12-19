package dsh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

const (
	pngBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAIAAAD91JpzAAAAEUlEQVR4nGP4z8DA8B+MgBgAHfAD/dPQfSYAAAAASUVORK5CYII="
	pngURL    = "data:image/png;base64," + pngBase64
	pngRef    = `{"attachmentId":"abc","mediaType":"image/png","bytes":74,"width":2,"height":2}`
)

func withImage(records, ref string) string {
	return strings.Replace(records, `"content":[`, `"content":[{"type":"image","attachment":`+ref+`},`, 1)
}

func TestHistoryOnlyResolvesVisibleUserImages(t *testing.T) {
	records := withImage(older, pngRef) + "," + withImage(prompt, pngRef) + "," + reply
	// System context is logged with user/message too. Its images aren't user input.
	records = strings.Replace(records, `"text":"hidden"`, `"text":"hidden"},{"type":"image","attachment":`+pngRef, 1)
	a := adapterFor(t, events(records),
		rpcStep{"session/attachment", `"sessionId":"a"`, `{"attachment":` + pngRef + `,"data":"` + pngBase64 + `"}`})
	page, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{Limit: 1})
	if err != nil || len(page.Turns) != 1 || page.NextCursor == nil || *page.NextCursor != "5" {
		t.Fatalf("image history: %+v %v", page, err)
	}
	got := string(page.Turns[0])
	if !strings.Contains(got, pngURL) || !strings.Contains(got, "继续") || strings.Contains(got, "attachmentId") {
		t.Fatalf("wrong history %s", got)
	}
}

func TestHistoryUnavailableImageKeepsText(t *testing.T) {
	for _, result := range []string{"session/attachment-invalid", `{"attachment":` + pngRef + `,"data":"ZmFrZQ=="}`} {
		a := adapterFor(t, events(withImage(prompt, pngRef)), rpcStep{"session/attachment", `"attachmentId":"abc"`, result})
		page, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{})
		if err != nil || len(page.Turns) != 1 || !strings.Contains(string(page.Turns[0]), `{"type":"image"}`) || !strings.Contains(string(page.Turns[0]), "继续") {
			t.Fatalf("expected placeholder: %+v %v", page, err)
		}
	}
}

func TestImagePromptAndReplay(t *testing.T) {
	ctx := session.WithImages(context.Background(), []session.Image{{DataURL: pngURL}})
	ref := strings.TrimSuffix(pngRef, "}") + `,"name":"` + imageName(session.Images(ctx)[0]) + `"}`
	history := events(withImage(prompt, ref) + "," + reply)
	dir := t.TempDir()
	a := adapterFor(t, listed(dir), events(""),
		rpcStep{"session/prompt", `"data":"` + pngBase64 + `","mediaType":"image/png"`, `{"accepted":true}`},
		idle, history, listed(dir), history, listed(dir), history, listed(dir), history)
	discard := func(session.Event) error { return nil }
	for i := 0; i < 2; i++ {
		if err := a.SendSessionMessageWithID(ctx, "a", "继续", "retry-1", discard); err != nil {
			t.Fatal(err)
		}
	}
	other := session.WithImages(ctx, []session.Image{{DataURL: pngURL + "different"}})
	for _, changed := range []context.Context{context.Background(), other} {
		err := a.SendSessionMessageWithID(changed, "a", "继续", "retry-1", discard)
		if !errors.Is(err, session.ErrInvalid) {
			t.Fatalf("reused an image receipt with changed input: %v", err)
		}
	}
}

// Opt in only. The Web Host uses a temporary profile and a loopback model.
func TestWebHostImageRoundTrip(t *testing.T) {
	exe := os.Getenv("SESSIONHUB_TEST_DSH")
	if exe == "" {
		t.Skip("set SESSIONHUB_TEST_DSH to test native image attachments")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("DSH_HOME", filepath.Join(root, "images"))
	t.Setenv("DSH_TELEMETRY_DISABLED", "1")
	t.Setenv("DEEPSEEK_API_KEY", "sessionhub-local-fixture")
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Messages []struct{ Content json.RawMessage }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		seen := false
		for _, message := range request.Messages {
			if bytes.Contains(message.Content, []byte(`"type":"image"`)) {
				seen = true
			}
		}
		// DSH may separately request a text-only title for the session.
		if seen {
			calls.Add(1)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, modelResponse)
	}))
	defer model.Close()
	t.Setenv("DEEPSEEK_BASE_URL", model.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	host, err := Start(ctx, exe)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	ctx = session.WithImages(ctx, []session.Image{{DataURL: pngURL}})
	var id, requestID string
	err = host.StartSession(ctx, root, "image-fixture", func(event session.Event) error {
		if event.Type == "session.created" {
			id, requestID = event.SessionID, event.RequestID
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := host.SendSessionMessageWithID(ctx, id, "image-fixture", requestID, func(session.Event) error { return nil }); err != nil {
		t.Fatal(err)
	}
	page, err := host.ReadSessionHistory(ctx, id, session.PageOptions{Limit: 5})
	if err != nil || calls.Load() != 1 || len(page.Turns) != 1 || !bytes.Contains(page.Turns[0], []byte("data:image/")) {
		t.Fatalf("native image roundtrip: image model calls %d, turns %s, err %v", calls.Load(), page.Turns, err)
	}
}

func TestImageBudgetSkipsRemainingAttachments(t *testing.T) {
	ref := &imageRef{ID: "a", Media: "image/png", Bytes: 74}
	msg := turn{Items: []item{{Content: []block{{Type: "image", ref: ref}}}}}
	a := adapterFor(t)
	for _, budget := range []imageBudget{{bytes: (8 << 20) - 73}, {reads: 64}, {elapsed: 3 * time.Second}} {
		a.resolveImages(context.Background(), "a", msg, &budget)
		if msg.Items[0].Content[0].URL != "" {
			t.Fatal("over-budget attachment loaded")
		}
	}
}

func TestHistorySyncLeavesPlaceholderWithoutAttachmentIO(t *testing.T) {
	a := adapterFor(t, events(withImage(prompt, pngRef)))
	page, err := a.ReadSessionHistory(context.Background(), "a", session.PageOptions{OmitImages: true})
	if err != nil || len(page.Turns) != 1 || !strings.Contains(string(page.Turns[0]), `{"type":"image"}`) {
		t.Fatalf("lost image placeholder: %s %v", page.Turns, err)
	}
}
