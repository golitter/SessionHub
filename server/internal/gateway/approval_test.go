package gateway

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestApprovalForwarding(t *testing.T) {
	for _, m := range machines {
		id := qualified(m, "sessions", "x/y")
		for _, tc := range []struct {
			reply  string
			status int
		}{
			{`{"sessionId":"x/y","accepted":true}`, 202},
			{`{"sessionId":"x/y","accepted":false}`, 502},
			{`{"sessionId":"z","accepted":true}`, 502},
		} {
			calls := 0
			const decision = `{"decision":"decline","turnId":"t","approvalToken":"key"}`
			h := New("browser", machines, link{do: func(ctx context.Context, proxy, agent, method, path string, b []byte) (*http.Response, error) {
				calls++
				if proxy != m.ID || agent != m.Agent || method != "POST" || path != "/api/v1/sessions/x%2Fy/approval" || string(b) != decision {
					t.Fatal(proxy, agent, method, path)
				}
				return result(202, tc.reply)
			}})
			path := "sessions/" + id + "/approval"
			if w := call(h, "POST", path, decision, "machine"); w.Code != 401 {
				t.Fatal(w.Code)
			}
			if w := call(h, "POST", path+"?token=x", decision, "browser"); w.Code != 400 {
				t.Fatal(w.Code)
			}
			w := call(h, "POST", path, decision, "browser")
			if w.Code != tc.status || calls != 1 || w.Code == 202 && !strings.Contains(w.Body.String(), id) {
				t.Fatal(w.Code, w.Body, calls)
			}
		}
	}
}

func TestApprovalCapabilityPerAgent(t *testing.T) {
	h := New("browser", machines[:2], link{do: func(ctx context.Context, proxy, agent, method, path string, b []byte) (*http.Response, error) {
		if agent == "dsh" {
			return result(200, `{"projects":[]}`)
		}
		return result(200, `{"projects":[],"approvals":true}`)
	}})
	w := call(h, "GET", "projects", "", "browser")
	if w.Code != 200 || strings.Count(w.Body.String(), `"approvals":true`) != 2 {
		t.Fatal(w.Code, w.Body)
	}
}
