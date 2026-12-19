package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"time"

	"sessionhub/internal/bridge"
	"sessionhub/server/internal/registry"
	"sessionhub/server/internal/relay"
)

func (g gateway) route(kind, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, native, ok := g.resolve(r.PathValue("id"), kind)
		if !ok {
			fail(w, 404, "unknown_target", "unknown session or project")
			return
		}
		path := "/api/v1/" + kind + "/" + url.PathEscape(native) + "/" + action
		if action == "files" && (r.Method != http.MethodGet || !bridge.ValidFileQuery(r.URL.RawQuery)) {
			fail(w, 400, "invalid_file", "expected a single file ID")
			return
		}
		var body []byte
		if r.Method == "POST" {
			if r.URL.RawQuery != "" {
				fail(w, 400, "invalid_query", "unexpected query parameters")
				return
			}
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				fail(w, 415, "invalid_content_type", "use Content-Type: application/json")
				return
			}
			var err error
			body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, bridge.MaxBody))
			if err != nil || !json.Valid(body) {
				if action == "images" {
					var limit *http.MaxBytesError
					switch {
					case errors.As(err, &limit):
						fail(w, 413, "upload_too_large", "图片分块超过 1 MiB，请刷新网页后重试")
					case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded):
						fail(w, 408, "upload_timeout", "图片上传超时，请检查网络后重试")
					case err != nil:
						fail(w, 400, "upload_interrupted", "图片上传中断，请检查网络后重试")
					default:
						fail(w, 400, "invalid_body", "图片分块格式异常，请更换浏览器后重试")
					}
					return
				}
				fail(w, 400, "invalid_body", "provide a JSON object up to 1 MiB")
				return
			}
		} else if r.URL.RawQuery != "" {
			path += "?" + r.URL.RawQuery
		}
		if len(path) > bridge.MaxPath {
			fail(w, 414, "invalid_path", "request URI too long")
			return
		}

		ctx := r.Context()
		decision := action == "stop" || action == "approval"
		receipt := action == "queue" || decision
		if action == "images" || action == "history" || action == "files" || receipt {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
		}
		resp, err := g.hub.Do(ctx, p.ID, p.Agent, r.Method, path, body)
		if errors.Is(err, relay.ErrOffline) {
			fail(w, 503, "proxy_offline", "此代理已离线")
			return
		}
		if err != nil {
			interrupted(w)
			return
		}
		defer resp.Body.Close()
		if action == "images" && resp.StatusCode < 400 {
			var receipt struct {
				ID     string `json:"imageId"`
				Offset int    `json:"offset"`
			}
			if resp.StatusCode != 200 || !readJSON(resp.Body, 1024, &receipt) || !bridge.ValidID(receipt.ID) || receipt.Offset <= 0 {
				interrupted(w)
				return
			}
			writeJSON(w, 200, receipt)
			return
		}
		if resp.StatusCode >= 400 {
			// These are session errors, never a challenge to the browser login.
			var failure object
			if resp.StatusCode == 401 || resp.StatusCode > 599 || !readJSON(resp.Body, 1<<20, &failure) || failure == nil {
				interrupted(w)
				return
			}
			writeJSON(w, resp.StatusCode, failure)
			return
		}
		if action == "files" {
			forwardOutput(w, resp, native, r.PathValue("id"), r.URL.Query().Get("id"))
			return
		}
		if action == "history" || receipt {
			expected := 200
			if receipt {
				expected = 202
			}
			var response object
			if resp.StatusCode != expected || !readJSON(resp.Body, 64<<20, &response) || response.text("sessionId") != native ||
				(decision && string(response["accepted"]) != "true") {
				interrupted(w)
				return
			}
			response.put("sessionId", r.PathValue("id"))
			writeJSON(w, expected, response)
			return
		}
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/x-ndjson" {
			interrupted(w)
			return
		}
		if kind == "projects" {
			native = ""
		}
		stream(w, resp.Body, p, native)
	}
}

func interrupted(w http.ResponseWriter) {
	fail(w, 502, "proxy_interrupted", "代理响应中断，请刷新会话核对结果")
}

// Validate each complete event before exposing it. Once streaming has begun
// an interrupted connection ends without a terminal event. The browser will
// reconcile the last accepted turn against history instead of resending it.
func stream(w http.ResponseWriter, body io.Reader, p registry.Proxy, native string) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	controller := http.NewResponseController(w)
	sent := false
	for scanner.Scan() {
		var event object
		if json.Unmarshal(scanner.Bytes(), &event) != nil || event == nil || !rewrite(event, p, &native) {
			break
		}
		if !sent {
			w.Header().Set("Content-Type", "application/x-ndjson")
		}
		_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if json.NewEncoder(w).Encode(event) != nil || controller.Flush() != nil {
			return
		}
		_ = controller.SetWriteDeadline(time.Time{})
		sent = true
	}
	if !sent {
		interrupted(w)
	}
}

func rewrite(event object, p registry.Proxy, native *string) bool {
	if event.text("type") == "session.created" {
		id := event.text("sessionId")
		if *native != "" || !usable(id) {
			return false
		}
		*native = id
		event.source(p, id)
	}
	if *native == "" {
		return false
	}
	id := qualified(p, "sessions", *native)
	_, identified := event["sessionId"]
	if identified {
		if event.text("sessionId") != *native {
			return false
		}
		event.put("sessionId", id)
	}
	if raw, ok := event["params"]; ok {
		var params object
		if json.Unmarshal(raw, &params) != nil || params == nil {
			return false
		}
		if _, ok := params["threadId"]; ok {
			if params.text("threadId") != *native {
				return false
			}
			identified = true
			params.put("threadId", id)
			event["params"], _ = json.Marshal(params)
		}
	}
	return identified
}
