package gateway

import (
	"context"
	"net/http"
	"sessionhub/internal/bridge"
	"testing"
)

func TestImageUploadRouting(t *testing.T) {
	p := machines[1]
	for _, kind := range []string{"sessions", "projects"} {
		id := qualified(p, kind, "same/name")
		payload := `{"offset":0,"data":"data:image/png;base64,abc"}`
		h := New("browser", machines, link{do: func(ctx context.Context, proxy, agent, method, path string, b []byte) (*http.Response, error) {
			if proxy != p.ID || agent != p.Agent || !bridge.ValidRequest(method, path, b) || path != "/api/v1/"+kind+"/same%2Fname/images" || string(b) != payload {
				t.Fatal(proxy, agent, method, path)
			}
			return result(200, `{"imageId":"123abc","offset":25,"extra":"ignored"}`)
		}})
		w := call(h, "POST", kind+"/"+id+"/images", payload, "browser")
		if w.Code != 200 || w.Body.String() != `{"imageId":"123abc","offset":25}`+"\n" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}
