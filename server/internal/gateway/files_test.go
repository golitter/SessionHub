package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"sessionhub/internal/bridge"
)

func TestSessionOutput(t *testing.T) {
	file := strings.Repeat("a", 64)
	const good = `{"sessionId":"a/b","name":"报告.md","kind":"markdown","size":2,"data":"aGk=","id":"`
	content := good + file + `"}`
	for _, p := range machines {
		global := qualified(p, "sessions", "a/b")
		path := "sessions/" + global + "/files?id=" + file
		calls := 0
		h := New("browser", machines, link{do: func(ctx context.Context, proxy, agent, method, target string, body []byte) (*http.Response, error) {
			calls++
			if _, ok := ctx.Deadline(); !ok || method != "GET" || target != "/api/v1/sessions/a%2Fb/files?id="+file || !bridge.ValidRequest(method, target, body) || proxy != p.ID || agent != p.Agent {
				t.Fatal(proxy, agent, target)
			}
			return result(200, content)
		}})
		if w := call(h, "GET", path, "", "machine"); w.Code != 401 {
			t.Fatal(w.Code)
		}
		if w := call(h, "HEAD", path, "", "browser"); w.Code != 400 {
			t.Fatal("unexpected HEAD status", w.Code)
		}
		for _, bad := range []string{
			path + "&path=x", path + "&id=" + file, strings.TrimSuffix(path, file) + "../config",
			strings.Replace(path, global, qualified(p, "projects", "a/b"), 1),
		} {
			if w := call(h, "GET", bad, "", "browser"); w.Code != 400 && w.Code != 404 {
				t.Fatal(bad, w.Code)
			}
		}
		w := call(h, "GET", path, "", "browser")
		var v object
		if calls != 1 || w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.text("sessionId") != global || v.text("id") != file || v.text("data") != "aGk=" {
			t.Fatal(calls, w.Code, w.Body)
		}
	}
	for _, bad := range []string{
		strings.Replace(content, "a/b", "other", 1),
		strings.Replace(content, file, strings.Repeat("b", 64), 1),
		strings.Replace(content, "报告.md", "../x", 1),
		strings.Replace(content, "markdown", "html", 1),
		strings.Replace(content, "aGk=", "???", 1),
		strings.Replace(content, `"size":2`, `"size":1`, 1),
		strings.Replace(content, `"data":"aGk="`, `"data":null`, 1),
		content + "!",
	} {
		h := New("browser", machines, link{do: func(context.Context, string, string, string, string, []byte) (*http.Response, error) {
			return result(200, bad)
		}})
		w := call(h, "GET", "sessions/"+qualified(machines[0], "sessions", "a/b")+"/files?id="+file, "", "browser")
		if w.Code != 502 || strings.Contains(w.Body.String(), "aGk=") {
			t.Fatal(w.Code, w.Body)
		}
	}
}
