package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"sessionhub/internal/bridge"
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

func TestImageBodyFailure(t *testing.T) {
	h := New("browser", machines, link{do: func(context.Context, string, string, string, string, []byte) (*http.Response, error) {
		t.Fatal("forwarded failed upload")
		return nil, nil
	}})
	for _, tc := range []struct {
		body   io.Reader
		status int
		code   string
	}{
		{iotest.ErrReader(context.DeadlineExceeded), 408, "upload_timeout"},
		{iotest.ErrReader(io.ErrUnexpectedEOF), 400, "upload_interrupted"},
		{strings.NewReader("{"), 400, "invalid_body"},
		{strings.NewReader(strings.Repeat("a", bridge.MaxBody+1)), 413, "upload_too_large"},
	} {
		r := httptest.NewRequest("POST", "/api/v1/projects/"+qualified(machines[0], "projects", "foo")+"/images", tc.body)
		r.Header.Set("Authorization", "Bearer browser")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Errorf("%s got %d %s", tc.code, w.Code, w.Body.String())
		}
	}
}
