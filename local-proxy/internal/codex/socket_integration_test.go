//go:build unix

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// Two real clients share one isolated App Server. Only the Responses endpoint
// is simulated. No account, project, socket or environment from Desktop is used.
func TestSharedSocketNative(t *testing.T) {
	exe := os.Getenv("SESSIONHUB_TEST_CODEX_SOCKET")
	if exe == "" {
		t.Skip("set SESSIONHUB_TEST_CODEX_SOCKET to the local Codex CLI for this Unix integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	held, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var failNext atomic.Bool
	const modelName, effort = "gpt-5.3-codex", "low"
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			http.NotFound(w, r)
			return
		}
		n := calls.Add(1)
		if n == 3 {
			body, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Contains(body, []byte(`"input_image"`)) || !bytes.Contains(body, []byte(testPNG)) {
				t.Errorf("missing image in direct model request: %v", err)
			}
		}
		if n >= 4 {
			var body struct {
				Model     string
				Reasoning struct{ Effort string }
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != modelName || body.Reasoning.Effort != effort {
				t.Errorf("model request %d: %q / %q, decode: %v", n, body.Model, body.Reasoning.Effort, err)
			}
		}
		_, _ = io.Copy(io.Discard, r.Body)
		if failNext.Swap(false) {
			http.Error(w, "simulated model failure", http.StatusBadRequest)
			return
		}
		if n == 4 {
			close(held)
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `event: response.created
data: {"type":"response.created","response":{"id":"resp_%[1]d"}}

event: response.output_item.added
data: {"type":"response.output_item.added","item":{"id":"msg_%[1]d","type":"message","role":"assistant","content":[]}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","delta":"OK"}

event: response.output_item.done
data: {"type":"response.output_item.done","item":{"id":"msg_%[1]d","type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_%[1]d","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}

`, n)
	}))
	t.Cleanup(model.Close)

	a, project := nativeSocket(t, ctx, exe, model.URL)
	observer, err := a.open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.close()
	create := func(text string) string {
		t.Helper()
		var id string
		err := a.StartSession(ctx, project, text, func(e session.Event) error {
			if e.Type == "session.created" {
				id = e.SessionID
			}
			return nil
		})
		if err != nil || id == "" {
			t.Fatalf("create: %v, %s", err, id)
		}
		return id
	}
	first := create("hi")
	for {
		m, err := observer.next(ctx)
		if err != nil {
			t.Fatalf("no new thread notification on the existing connection: %v", err)
		}
		var started openedThread
		if m.Method == "thread/started" && json.Unmarshal(m.Params, &started) == nil && started.Thread.ID == first {
			break
		}
	}
	other := create("control")
	list, err := a.ListSessions(ctx, project, session.PageOptions{Limit: 10})
	if err != nil || len(list.Sessions) != 2 {
		t.Fatalf("list: %v, %v", list, err)
	}
	history := func(id string) []json.RawMessage {
		t.Helper()
		page, err := a.ReadSessionHistory(ctx, id, session.PageOptions{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return page.Turns
	}
	before := history(other)
	discard := func(session.Event) error { return nil }
	withImage := session.WithImages(ctx, []session.Image{{DataURL: testPNG}})
	if err := a.SendSessionMessage(withImage, first, "direct", discard); err != nil {
		t.Fatal(err)
	}

	// Let the other client hold a live turn, then confirm enqueue exactly once.
	if err := observer.call(ctx, "thread/resume", map[string]any{"threadId": first, "excludeTurns": true}, nil, nil); err != nil {
		t.Fatal(err)
	}
	params := map[string]any{
		"threadId": first, "input": []map[string]string{{"type": "text", "text": "hold"}},
		"model": modelName, "effort": effort,
	}
	if err := observer.call(ctx, "turn/start", params, nil, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal("missing active turn")
	}
	if err := a.SendSessionMessage(ctx, first, "queued", discard); !errors.Is(err, session.ErrActiveWriter) {
		t.Fatalf("expected busy before confirmation: %v", err)
	}
	if receipt, err := a.QueueSessionMessage(ctx, first, "queued", "fixture-queue"); err != nil || receipt == "" {
		t.Fatalf("queue: %q %v", receipt, err)
	}
	close(release)
	for completed := 0; completed < 2; {
		m, err := observer.next(ctx)
		if err != nil {
			t.Fatalf("waiting for queued turn: %v", err)
		}
		var event turnNotification
		if m.Method == "turn/completed" && json.Unmarshal(m.Params, &event) == nil && event.ThreadID == first && event.Turn.Status == "completed" {
			completed++
		}
	}
	turns := history(first)
	if len(turns) != 4 || calls.Load() != 5 {
		t.Fatalf("expected four turns in first and one in control; got %d turns, %d model calls", len(turns), calls.Load())
	}
	for i, text := range []string{"queued", "hold", "direct", "hi"} {
		if !bytes.Contains(turns[i], []byte(`"text":"`+text+`"`)) {
			t.Fatalf("missing %s in turn %d", text, i)
		}
		if hasUserImage(t, turns[i], testPNG) != (text == "direct") {
			t.Fatalf("unexpected image association for turn %d", i)
		}
	}
	// Only the other client set these parameters. The list and the next
	// ordinary proxy turn must match what the model actually received.
	list, err = a.ListSessions(ctx, project, session.PageOptions{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var listed session.Session
	for _, s := range list.Sessions {
		if s.ID == first {
			listed = s
		}
	}
	if listed.Model != modelName || listed.ReasoningEffort != effort {
		t.Fatalf("shared list lost model settings: %+v", listed)
	}
	var accepted session.Event
	err = a.SendSessionMessage(ctx, first, "continue", func(e session.Event) error {
		if e.Type == "turn.accepted" {
			accepted = e
		}
		return nil
	})
	if err != nil || accepted.Model != modelName || accepted.ReasoningEffort != effort {
		t.Fatalf("shared resume lost model settings: %+v, %v", accepted, err)
	}

	// A model error can leave the shared server reporting systemError
	// until another client explicitly starts a new turn.
	failNext.Store(true)
	if err := a.SendSessionMessage(ctx, first, "will fail", discard); err == nil {
		t.Fatal("model error reported as success")
	}
	turns = history(first)
	if len(turns) != 6 || calls.Load() != 7 || !bytes.Contains(turns[0], []byte(`"status":"failed"`)) {
		t.Fatalf("expected one failed turn, got %d turns and %d model calls", len(turns), calls.Load())
	}
	if err := a.SendSessionMessage(ctx, first, "manual follow-up", discard); err != nil {
		t.Fatalf("cannot continue after a model failure: %v", err)
	}
	turns = history(first)
	if len(turns) != 7 || calls.Load() != 8 || !bytes.Contains(turns[0], []byte(`"text":"manual follow-up"`)) {
		t.Fatalf("expected exactly one new turn, got %d turns and %d model calls", len(turns), calls.Load())
	}
	after := history(other)
	if len(before) != 1 || len(after) != 1 || !bytes.Equal(before[0], after[0]) {
		t.Fatal("control thread changed")
	}
}

func hasUserImage(t *testing.T, raw json.RawMessage, dataURL string) bool {
	t.Helper()
	var turn struct {
		Items []struct {
			Type    string
			Content []struct{ Type, URL string }
		}
	}
	if err := json.Unmarshal(raw, &turn); err != nil {
		t.Fatal(err)
	}
	for _, item := range turn.Items {
		if item.Type != "userMessage" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "image" && part.URL == dataURL {
				return true
			}
		}
	}
	return false
}

func nativeProject(t *testing.T, model string) (string, string) {
	t.Helper()
	root, err := os.MkdirTemp("", "sh-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	home, project := filepath.Join(root, "data"), filepath.Join(root, "project")
	tmp := filepath.Join(root, "tmp")
	for _, dir := range []string{home, project, tmp} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	conf := fmt.Sprintf(`model = "gpt-5.4"
model_provider = "fixture"
sandbox_mode = "read-only"
[model_providers.fixture]
name = "Loopback"
base_url = "%s/v1"
wire_api = "responses"
env_key = "SESSIONHUB_LOCAL_FIXTURE"
`, model)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(conf), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", home)
	return root, project
}

func nativeSocket(t *testing.T, ctx context.Context, exe, model string) (Adapter, string) {
	t.Helper()
	root, project := nativeProject(t, model)
	home, path, tmp := filepath.Join(root, "data"), filepath.Join(root, "socket"), filepath.Join(root, "tmp")
	cmd := exec.CommandContext(ctx, exe, "app-server", "--listen", "unix://"+path)
	cmd.Dir = project
	cmd.Stderr = os.Stderr
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + root, "CODEX_HOME=" + home,
		"TMPDIR=" + tmp, "XDG_RUNTIME_DIR=" + tmp, "SESSIONHUB_LOCAL_FIXTURE=test",
	}
	// Also stop any native process started by the npm launcher.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })
	for deadline := time.Now().Add(10 * time.Second); ; {
		if _, err := socketTarget(path); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Codex did not open its test socket")
		}
		time.Sleep(20 * time.Millisecond)
	}
	return Adapter{SocketPath: path}, project
}
