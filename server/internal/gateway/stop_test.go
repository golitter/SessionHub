package gateway

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestForwardStopToOriginalProxyOnly(t *testing.T) {
	id := qualified(machines[2], "sessions", "a/b")
	const body = `{"stopToken":"secret","turnId":"one"}`
	for _, tc := range []struct {
		status int
		reply  string
		want   int
	}{
		{202, `{"sessionId":"a/b","accepted":true}`, 202},
		{202, `{"sessionId":"a/b","accepted":false}`, 502},
		{202, `{"sessionId":"other","accepted":true}`, 502},
		{409, `{"error":"already finished"}`, 409},
	} {
		calls := 0
		h := New("browser", machines, link{do: func(ctx context.Context, proxy, agent, method, path string, b []byte) (*http.Response, error) {
			calls++
			if proxy != "b" || agent != "codex" || method != "POST" || path != "/api/v1/sessions/a%2Fb/stop" || string(b) != body {
				t.Fatalf("wrong target %s %s %s %s", proxy, agent, method, path)
			}
			if _, ok := ctx.Deadline(); !ok {
				t.Error("missing deadline")
			}
			return result(tc.status, tc.reply)
		}})
		w := call(h, "POST", "sessions/"+id+"/stop", body, "browser")
		if w.Code != tc.want || calls != 1 || tc.want == 202 && !strings.Contains(w.Body.String(), id) {
			t.Errorf("status %d body %s calls %d", w.Code, w.Body, calls)
		}
	}
}
