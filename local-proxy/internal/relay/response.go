package relay

import (
	"net/http"

	"sessionhub/internal/bridge"
)

// A synchronous writer keeps slow receivers from queuing unbounded events.
type responseWriter struct {
	header  http.Header
	send    func(bridge.Frame) error
	started bool
	err     error
}

func (w *responseWriter) Header() http.Header { return w.header }

func (w *responseWriter) WriteHeader(status int) {
	if !w.started {
		w.started = true
		w.err = w.send(bridge.Frame{Type: "response", Status: status, ContentType: w.header.Get("Content-Type")})
	}
}

func (w *responseWriter) Write(data []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	written := 0
	for w.err == nil && len(data) > 0 {
		size := min(len(data), bridge.ChunkSize)
		w.err = w.send(bridge.Frame{Type: "chunk", Data: data[:size]})
		if w.err == nil {
			written += size
			data = data[size:]
		}
	}
	return written, w.err
}

func (w *responseWriter) FlushError() error {
	w.WriteHeader(http.StatusOK)
	return w.err
}
