package dsh

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

func TestNativeStopDSH(t *testing.T) {
	exe := os.Getenv("SESSIONHUB_TEST_DSH")
	if exe == "" {
		t.Skip("set SESSIONHUB_TEST_DSH for the isolated native host test")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("DSH_HOME", filepath.Join(root, "dsh"))
	t.Setenv("DSH_TELEMETRY_DISABLED", "1")
	t.Setenv("DEEPSEEK_API_KEY", "sessionhub-loopback-fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	running := make(chan struct{}, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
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
	t.Setenv("DEEPSEEK_BASE_URL", model.URL)
	a, err := Start(ctx, exe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	accepted := make(chan session.Event, 1)
	done := make(chan error, 1)
	project := t.TempDir()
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
	if err := <-done; err == nil || err.Error() != "已停止生成" {
		t.Fatalf("unexpected turn result %v", err)
	}
}
