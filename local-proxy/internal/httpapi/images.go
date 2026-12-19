package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"sessionhub/local-proxy/internal/session"
)

// A handle is local to this proxy and target. Only the final message consumes
// it. Abandoned parts expire without starting a session or touching disk.
type imageUpload struct {
	target  string
	data    strings.Builder
	chunks  int
	expires time.Time
	timer   *time.Timer
}
type imageStore struct {
	mu      sync.Mutex
	uploads map[string]*imageUpload
	bytes   int
}

type imageChunk struct {
	ID     string `json:"imageId"`
	Offset int    `json:"offset"`
	Data   string `json:"data"`
}

func (s *imageStore) drop(id string) {
	s.uploads[id].timer.Stop()
	s.bytes -= s.uploads[id].data.Len()
	delete(s.uploads, id)
}

func (s *imageStore) append(target string, part imageChunk) (string, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	invalid := errors.New("invalid or expired image upload")
	if len(part.Data) == 0 || len(part.Data) > 768<<10 || part.Offset < 0 {
		return "", 0, invalid
	}
	if s.bytes+len(part.Data) > 32<<20 {
		return "", 0, errors.New("image buffer full; try again later")
	}
	id := part.ID
	now := time.Now()
	if id == "" {
		if part.Offset != 0 || !strings.HasPrefix(part.Data, "data:image/") || len(s.uploads) >= 128 {
			return "", 0, invalid
		}
		var random [16]byte
		if _, err := rand.Read(random[:]); err != nil {
			return "", 0, invalid
		}
		id = hex.EncodeToString(random[:])
		if s.uploads == nil {
			s.uploads = make(map[string]*imageUpload)
		}
		upload := &imageUpload{target: target, expires: now.Add(5 * time.Minute)}
		s.uploads[id] = upload
		upload.timer = time.AfterFunc(time.Until(upload.expires), func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.uploads[id] == upload {
				s.drop(id)
			}
		})
	}
	u := s.uploads[id]
	if u == nil || u.target != target || !now.Before(u.expires) || u.data.Len() != part.Offset || u.chunks >= 48 ||
		part.Offset+len(part.Data) > base64.StdEncoding.EncodedLen(session.MaxImageBytes)+32 {
		return "", 0, invalid
	}
	u.data.WriteString(part.Data)
	u.chunks++
	s.bytes += len(part.Data)
	return id, u.data.Len(), nil
}

func (s *imageStore) take(target string, ids []string) ([]session.Image, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(ids) > session.MaxImages {
		return nil, session.ErrInvalid
	}
	images := make([]session.Image, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		u := s.uploads[id]
		if u == nil || u.target != target || seen[id] || !time.Now().Before(u.expires) {
			return nil, session.ErrInvalid
		}
		seen[id] = true
		images = append(images, session.Image{DataURL: u.data.String()})
	}
	for _, id := range ids {
		s.drop(id)
	}
	return images, nil
}

func (a *api) upload(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var part imageChunk
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if !jsonContent(r) || r.URL.RawQuery != "" || dec.Decode(&part) != nil || dec.Decode(new(any)) != io.EOF {
			writeError(w, 400, "invalid image chunk")
			return
		}
		id, offset, err := a.images.append(kind+"/"+r.PathValue("id"), part)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"imageId": id, "offset": offset})
	}
}
