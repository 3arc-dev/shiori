// Package socketapi implements the local, length-prefixed shiori protocol.
package socketapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	Version       = 1
	RequestLimit  = 1 << 20
	ResponseLimit = 64 << 20
	readTimeout   = 2 * time.Minute
	writeTimeout  = 10 * time.Second
)

type request struct {
	Version int             `json:"v"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

type Handler func(context.Context, json.RawMessage) (any, *Error)
type Methods map[string]Handler

type response struct {
	Version int             `json:"v"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

func readFrame(r io.Reader, limit uint32) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > limit {
		return nil, errors.New("Invalid frame length")
	}
	body := make([]byte, n)
	_, err := io.ReadFull(r, body)
	return body, err
}

func writeFrame(w io.Writer, body []byte) error {
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	buffers := net.Buffers{header[:], body}
	_, err := buffers.WriteTo(w)
	return err
}

func encodeResponse(id json.RawMessage, result any, rpcErr *Error) []byte {
	r := response{Version: Version, ID: id, Error: rpcErr}
	if rpcErr == nil {
		var err error
		r.Result, err = json.Marshal(result)
		if err != nil {
			r.Error = &Error{"internal", "Could not generate a response"}
		}
	}
	// Avoid copying a result that already exceeds the frame budget.
	var body []byte
	if len(r.Result) <= ResponseLimit {
		body, _ = json.Marshal(r)
		if len(body) <= ResponseLimit {
			return body
		}
	}
	r.Result = nil
	r.Error = &Error{"response_too_large", "The response exceeds 64 MiB. Run shiori show <ID> --json for details"}
	body, _ = json.Marshal(r)
	return body
}

func serveConnection(parent context.Context, conn *net.UnixConn, methods Methods, disconnect context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	var jobs sync.WaitGroup
	defer func() {
		cancel()
		_ = conn.Close()
		if disconnect != nil {
			disconnect()
		}
		jobs.Wait()
	}()
	closeOnCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer closeOnCancel()
	var write sync.Mutex
	send := func(r request, result any, rpcErr *Error) {
		body := encodeResponse(r.ID, result, rpcErr)
		write.Lock()
		defer write.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := writeFrame(conn, body); err != nil {
			cancel()
		}
	}
	// Long polls and large reads must not consume the slots for control RPCs.
	control := make(chan struct{}, 32)
	reads := make(chan struct{}, 32)
	waits := make(chan struct{}, 32)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		body, err := readFrame(conn, RequestLimit)
		if err != nil {
			return
		}
		var r request
		if !utf8.Valid(body) || json.Unmarshal(body, &r) != nil || !validRequestID(r.ID) || r.Method == "" {
			send(request{}, nil, &Error{"invalid_request", "Invalid request"})
			continue
		}
		if r.Version != Version {
			send(r, nil, &Error{"unsupported_version", "Unsupported protocol version"})
			continue
		}
		handler, ok := methods[r.Method]
		if !ok {
			send(r, nil, &Error{"forbidden", "This method is unavailable on this connection"})
			continue
		}
		active := control
		switch r.Method {
		case "ui.waitChanges", "events.watch":
			active = waits
		case "threads.list", "threads.get", "projects.list", "skills.list", "models.list", "quota.get":
			active = reads
		}
		select {
		case active <- struct{}{}:
			jobs.Add(1)
			go func(r request, handler Handler, active chan struct{}) {
				defer jobs.Done()
				defer func() { <-active }()
				result, rpcErr := handler(ctx, r.Params)
				send(r, result, rpcErr)
			}(r, handler, active)
		default:
			send(r, nil, &Error{"capacity", "This connection has reached its concurrent request limit"})
		}
	}
}

func validRequestID(id json.RawMessage) bool {
	if len(id) == 0 || len(id) > 256 || bytes.Equal(id, []byte("null")) {
		return false
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(id))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return false
	}
	switch value.(type) {
	case string, json.Number:
		return true
	}
	return false
}
