package remote

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/socketapi"
)

// Gateway exposes pairing and explicitly permitted authenticated RPC methods.
type Gateway struct {
	Devices  *Devices
	Instance string
	Methods  socketapi.Methods
	Audit    *Audit
	Warn     func(error)
	mu       sync.Mutex
	failures int
	next     time.Time
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Context().Err() != nil {
		http.Error(w, "request canceled", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Origin") != "" {
		http.Error(w, "origin forbidden", http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case "/pair":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			http.Error(w, "content type", http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		var p struct {
			Code string `json:"code"`
			Name string `json:"name"`
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			http.Error(w, "invalid input", http.StatusBadRequest)
			return
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF || len(p.Code) != 43 || len(p.Name) == 0 || len(p.Name) > 128 || strings.TrimSpace(p.Name) != p.Name {
			http.Error(w, "invalid input", http.StatusBadRequest)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		now := time.Now()
		if now.Before(g.next) || g.failures >= 10 {
			http.Error(w, "retry later or request a new code", http.StatusTooManyRequests)
			return
		}
		d, token, err := g.Devices.Exchange(p.Code, p.Name, now)
		if errors.Is(err, ErrPairing) {
			g.failures++
			delay := time.Second << min(g.failures-1, 5)
			g.next = now.Add(delay)
			http.Error(w, "invalid or expired code", http.StatusUnauthorized)
			return
		}
		if err != nil {
			http.Error(w, "pairing failed", http.StatusInternalServerError)
			return
		}
		g.failures = 0
		g.next = time.Time{}
		d.TokenHash = ""
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"device": d, "token": token})
	case "/rpc":
		g.rpc(w, r)
	case "/health":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") || len(auth) != len("Bearer ")+43 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ok, err := g.Devices.AuthenticateAndTouch(strings.TrimPrefix(auth, "Bearer "), time.Now())
		if err != nil {
			http.Error(w, "authentication failed", http.StatusInternalServerError)
			return
		}
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "daemonInstanceId": g.Instance})
	default:
		http.NotFound(w, r)
	}
}

// NewCode resets the attempt budget when a local user explicitly starts pairing.
func (g *Gateway) NewCode(now time.Time) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	code, err := g.Devices.PairCode(now)
	if err == nil {
		g.failures = 0
		g.next = time.Time{}
	}
	return code, err
}

const rpcResponseLimit = 4 << 20

func (g *Gateway) rpc(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		http.Error(w, "content type", http.StatusUnsupportedMediaType)
		return
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") || len(auth) != len("Bearer ")+43 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	token := strings.TrimPrefix(auth, "Bearer ")
	device, ok, err := g.Devices.AuthenticateDeviceAndTouch(token, time.Now())
	if err != nil {
		http.Error(w, "authentication failed", 500)
		return
	}
	if !ok {
		http.Error(w, "unauthorized", 401)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, socketapi.RequestLimit))
	if err != nil {
		http.Error(w, "invalid input", 400)
		return
	}
	var req struct {
		Version *int            `json:"v"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if !utf8.Valid(body) || decoder.Decode(&req) != nil || decoder.Decode(&struct{}{}) != io.EOF || !validID(req.ID) || req.Method == "" || len(req.Params) == 0 || req.Params[0] != '{' {
		http.Error(w, "invalid request", 400)
		return
	}
	type response struct {
		Version int              `json:"v"`
		ID      json.RawMessage  `json:"id"`
		Result  any              `json:"result,omitempty"`
		Error   *socketapi.Error `json:"error,omitempty"`
	}
	reply := response{Version: 1, ID: req.ID}
	if req.Version == nil || *req.Version != 1 {
		reply.Error = &socketapi.Error{Code: "unsupported_version", Message: "unsupported version"}
	} else if req.Method == "devices.unregister" {
		var params map[string]json.RawMessage
		if json.Unmarshal(req.Params, &params) != nil || len(params) != 0 {
			reply.Error = &socketapi.Error{Code: "invalid_params", Message: "Invalid params fields"}
		} else if err := g.Devices.Revoke(device.ID); err != nil {
			reply.Error = &socketapi.Error{Code: "internal", Message: "device removal failed"}
		} else {
			reply.Result = struct{}{}
		}
	} else if localJudgeMethod(req.Method) {
		reply.Error = &socketapi.Error{Code: "forbidden", Message: "method forbidden"}
	} else if handler, exists := g.Methods[req.Method]; !exists {
		reply.Error = &socketapi.Error{Code: "forbidden", Message: "method forbidden"}
	} else {
		ctx := r.Context()
		cancel := func() {}
		if req.Method == "ui.waitChanges" {
			var registered bool
			ctx, cancel, registered = g.Devices.WaitContext(ctx, token)
			if !registered {
				reply.Error = &socketapi.Error{Code: "capacity", Message: "wait already active or device revoked"}
			} else {
				var timeout context.CancelFunc
				ctx, timeout = context.WithTimeout(ctx, 25*time.Second)
				defer timeout()
			}
		}
		if reply.Error == nil {
			reply.Result, reply.Error = handler(ctx, req.Params)
		}
		if cancel != nil {
			cancel()
		}
	}
	switch req.Method {
	case "threads.createDraft", "threads.saveDraft", "threads.send", "threads.enqueue", "threads.stop", "threads.answerPermission", "threads.archive", "devices.unregister":
		if g.Audit != nil && req.Version != nil && *req.Version == 1 {
			record := auditRecord{At: time.Now().UTC(), DeviceID: device.ID, Method: req.Method, ResultCode: "ok"}
			if reply.Error != nil {
				record.ResultCode = reply.Error.Code
			} else {
				// Only successful transaction results supply validated identifiers.
				b, _ := json.Marshal(reply.Result)
				var ids struct {
					ID     string `json:"id"`
					TurnID string `json:"turnId"`
				}
				if json.Unmarshal(b, &ids) == nil {
					record.ThreadID, record.TurnID = ids.ID, ids.TurnID
				}
			}
			if err := g.Audit.append(record); err != nil && g.Warn != nil {
				g.Warn(err)
			}
		}
	}
	data, err := json.Marshal(reply)
	if err != nil || len(data) > rpcResponseLimit {
		reply.Result = nil
		reply.Error = &socketapi.Error{Code: "response_too_large", Message: "response exceeds limit"}
		data, _ = json.Marshal(reply)
	}
	w.Header().Set("Content-Type", "application/json")
	if acceptsGzip(r.Header.Get("Accept-Encoding")) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Vary", "Accept-Encoding")
		z := gzip.NewWriter(w)
		_, _ = z.Write(data)
		_ = z.Close()
		return
	}
	_, _ = w.Write(data)
}

// These methods remain local even if accidentally added to a gateway registry.
func localJudgeMethod(method string) bool {
	switch method {
	case "autoApproval.history", "autoApproval.matches", "autoApproval.organize", "autoApproval.set", "autoApproval.test", "judgeSettings.get", "judgeSettings.set", "judgeKey.set", "judgeKey.clear", "threads.approvalRecovery", "threads.resolveApprovalOutcome":
		return true
	}
	return false
}

func validID(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > 256 {
		return false
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return false
	}
	switch v.(type) {
	case string, json.Number:
		return true
	}
	return false
}
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(fields[0]), "gzip") {
			for _, p := range fields[1:] {
				key, value, _ := strings.Cut(strings.TrimSpace(p), "=")
				if strings.TrimSpace(key) == "q" {
					q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
					return err == nil && q > 0 && q <= 1
				}
			}
			return true
		}
	}
	return false
}
