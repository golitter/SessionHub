package dsh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"sessionhub/local-proxy/internal/session"
)

func newID() (string, error) {
	var id [16]byte
	_, err := rand.Read(id[:])
	return hex.EncodeToString(id[:]), err
}

func (a *Adapter) call(ctx context.Context, method string, arg, target any) error {
	id, err := newID()
	if err != nil {
		return err
	}
	key := "request"
	if method == "session/list" {
		key = "_request"
	}
	args := any(map[string]any{key: arg})
	// The gateway's event RPC takes the correlation and outcome directly.
	if method == "$events/result" {
		args = arg
	}
	payload, err := json.Marshal(map[string]any{
		"type": "client-request", "rpcId": id, "method": method,
		"payload": map[string]any{"args": args},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/api/"+method, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("DSH %s: %w", method, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("DSH %s returned HTTP %d", method, res.StatusCode)
	}
	var reply struct {
		RPCID  string `json:"rpcId"`
		Result struct {
			OK    bool            `json:"ok"`
			Value json.RawMessage `json:"value"`
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"result"`
	}
	limit := int64(64 << 20)
	if method == "session/attachment" {
		// One base64 image plus the attachment metadata and RPC envelope.
		limit = 2 * session.MaxImageBytes
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, limit)).Decode(&reply); err != nil {
		return fmt.Errorf("read DSH %s: %w", method, err)
	}
	if reply.RPCID != id {
		return fmt.Errorf("DSH %s returned a different RPC ID", method)
	}
	if !reply.Result.OK {
		failure := reply.Result.Error
		var kind error
		switch failure.Code {
		case "session/writer-held", "session/agent-busy":
			kind = session.ErrBusy
		case "session/not-found", "subagent/not-found":
			kind = session.ErrNotFound
		case "subagent/catalog-diagnostic", "subagent/unauthorized":
			kind = session.ErrSubagentUnavailable
		case "session/attachment-invalid":
			return fmt.Errorf("%w: DSH refused this attachment: %s", session.ErrInvalid, failure.Message)
		case "gateway/bad-request":
			kind = session.ErrInvalid
		default:
			kind = errors.New("DSH request failed")
		}
		return fmt.Errorf("%w (%s): %s", kind, failure.Code, failure.Message)
	}
	if target == nil {
		return nil
	}
	if err := json.Unmarshal(reply.Result.Value, target); err != nil {
		return fmt.Errorf("decode DSH %s: %w", method, err)
	}
	return nil
}
