package dsh

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"sessionhub/local-proxy/internal/httpapi"
	"sessionhub/local-proxy/internal/session"
)

// Exercise the real POST while the first-message response is still open.
// In particular, stop must reach session/cancel before a refusal advances
// the native event log.
func TestNativeApprovalHTTPDSH(t *testing.T) {
	var asked atomic.Bool
	a, ctx := startApprovalFixture(t, "read-only", func() string {
		if asked.CompareAndSwap(false, true) {
			return toolResponse("write", `{"file_path":"report.md","content":"# Demo","sandbox_permissions":"workspace-write","justification":"write report"}`)
		}
		return modelResponse
	})
	cwd := t.TempDir()
	projects, err := httpapi.ConfigureProjects("dsh", []string{cwd})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(httpapi.NewHandlerWithMailLogin(a, "fixture", nil, projects...))
	defer ts.Close()
	post := func(path, body string, want int) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", ts.URL+"/api/v1/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer fixture")
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			resp.Body.Close()
			t.Fatalf("%s: %d, want %d", path, resp.StatusCode, want)
		}
		return resp
	}
	for _, stop := range []bool{true, false} {
		asked.Store(false)
		stream := post("projects/"+projects[0].ID+"/sessions", `{"text":"create report.md","approvals":true}`, 200)
		defer stream.Body.Close()
		dec := json.NewDecoder(stream.Body)
		next := func(kind string) session.Event {
			t.Helper()
			var e session.Event
			if err := dec.Decode(&e); err != nil || e.Type != kind {
				t.Fatalf("want %s, got %s (%s): %v", kind, e.Type, e.Message, err)
			}
			return e
		}
		created := next("session.created")
		ack := next("turn.accepted")
		prompt := next("approval.requested")
		if prompt.SessionID != created.SessionID || prompt.RequestID != created.RequestID || prompt.RequestID != ack.RequestID || prompt.Approval == nil || !strings.Contains(prompt.Approval.Detail, "report.md") {
			t.Fatal("wrong approval")
		}
		path := "sessions/" + created.SessionID
		grant := fmt.Sprintf(`{"requestId":%q,"approvalToken":%q,"decision":"accept"}`, ack.RequestID, prompt.ApprovalToken)
		if stop {
			post(path+"/stop", fmt.Sprintf(`{"requestId":%q,"stopToken":%q}`, ack.RequestID, ack.StopToken), 202).Body.Close()
		} else {
			post(path+"/approval", grant, 202).Body.Close()
		}
		next("approval.resolved")
		post(path+"/approval", grant, 409).Body.Close()
		if stop {
			if !strings.Contains(next("turn.error").Message, "已停止生成") {
				t.Fatal("missing stop confirmation")
			}
		} else {
			next("dsh.event")
			if next("dsh.event").Method != "turn/completed" {
				t.Fatal("missing completion")
			}
		}
		data, err := os.ReadFile(filepath.Join(cwd, "report.md"))
		if stop && !os.IsNotExist(err) || !stop && (err != nil || string(data) != "# Demo") {
			t.Fatalf("stop %v: %q %v", stop, data, err)
		}
	}
}
