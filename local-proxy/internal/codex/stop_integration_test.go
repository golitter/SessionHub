//go:build unix

package codex

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

func TestNativeStopCodex(t *testing.T) {
	exe := os.Getenv("SESSIONHUB_TEST_CODEX_SOCKET")
	if exe == "" {
		t.Skip("set SESSIONHUB_TEST_CODEX_SOCKET for the isolated native socket test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	running := make(chan struct{}, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			http.NotFound(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case running <- struct{}{}:
		case <-ctx.Done():
			return
		}
		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	t.Cleanup(model.Close)
	a, project := nativeSocket(t, ctx, exe, model.URL)
	accepted := make(chan session.Event, 1)
	done := make(chan error, 1)
	go func() {
		done <- a.StartSession(ctx, project, "stop test", func(e session.Event) error {
			if e.Type == "turn.accepted" {
				accepted <- e
			}
			return nil
		})
	}()
	select {
	case <-running:
	case err := <-done:
		t.Fatalf("turn ended early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case e := <-accepted:
		if e.Stop == nil {
			t.Fatal("missing native stop handle")
		}
		if err := e.Stop(ctx); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("unexpected turn result %v", err)
	}
}
