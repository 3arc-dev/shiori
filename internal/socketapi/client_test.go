package socketapi

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func clientPipe(t *testing.T) (*Client, net.Conn) {
	t.Helper()
	left, right := net.Pipe()
	client := NewClient(left)
	t.Cleanup(func() { client.Close(); right.Close() })
	if err := right.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return client, right
}

func receiveRequest(t *testing.T, conn net.Conn, method string) request {
	t.Helper()
	body, err := readFrame(conn, RequestLimit)
	if err != nil {
		t.Fatal(err)
	}
	var r request
	if json.Unmarshal(body, &r) != nil || r.Version != Version || r.Method != method || !validRequestID(r.ID) {
		t.Fatalf("unexpected request: %.200s", body)
	}
	return r
}

func TestClientConcurrentCallsAndLateReply(t *testing.T) {
	c, peer := clientPipe(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	wait := make(chan error, 1)
	go func() { wait <- c.Call(waitCtx, "ui.waitChanges", map[string]int{"generation": 1}, nil) }()
	first := receiveRequest(t, peer, "ui.waitChanges")
	done := make(chan error, 1)
	var result string
	go func() { done <- c.Call(ctx, "threads.list", nil, &result) }()
	second := receiveRequest(t, peer, "threads.list")
	if string(first.ID) == string(second.ID) || string(second.Params) != "{}" {
		t.Fatal("expected distinct IDs and empty object params")
	}
	if err := writeFrame(peer, encodeResponse(second.ID, "sessions", nil)); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || result != "sessions" {
		t.Fatalf("list: %q, %v", result, err)
	}
	cancelWait()
	if err := <-wait; !errors.Is(err, context.Canceled) {
		t.Fatalf("wait: %v", err)
	}
	go func() { done <- c.Call(ctx, "threads.stop", nil, nil) }()
	third := receiveRequest(t, peer, "threads.stop")
	if err := writeFrame(peer, encodeResponse(first.ID, nil, nil)); err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(peer, encodeResponse(third.ID, nil, &Error{"conflict", "Turn changed"})); err != nil {
		t.Fatal(err)
	}
	if err, ok := (<-done).(*Error); !ok || err.Code != "conflict" {
		t.Fatalf("expected RPC conflict, got %v", err)
	}
}

func TestClientDisconnectFailsAllCalls(t *testing.T) {
	c, peer := clientPipe(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 2)
	for _, method := range []string{"ui.waitChanges", "threads.send"} {
		go func() { done <- c.Call(ctx, method, nil, nil) }()
		receiveRequest(t, peer, method)
	}
	peer.Close()
	for range 2 {
		if err := <-done; !errors.Is(err, io.EOF) {
			t.Fatalf("pending call: %v", err)
		}
	}
	if err := c.Call(ctx, "threads.send", nil, nil); !errors.Is(err, io.EOF) {
		t.Fatalf("call after disconnect: %v", err)
	}
}

func TestClientFrameLimitsAndInvalidReplies(t *testing.T) {
	c, _ := clientPipe(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := c.Call(ctx, "threads.send", strings.Repeat("x", RequestLimit), nil); err == nil || ctx.Err() != nil {
		t.Fatalf("oversize request: %v", err)
	}

	for name, reply := range map[string]string{
		"oversize":       "",
		"version":        `{"v":2,"id":1,"result":0}`,
		"null ID":        `{"v":1,"id":null,"result":0}`,
		"unknown ID":     `{"v":1,"id":2,"result":0}`,
		"missing result": `{"v":1,"id":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, peer := clientPipe(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- c.Call(ctx, "app.status", nil, nil) }()
			receiveRequest(t, peer, "app.status")
			var err error
			if reply == "" {
				err = binary.Write(peer, binary.BigEndian, uint32(ResponseLimit+1))
			} else {
				err = writeFrame(peer, []byte(reply))
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; err == nil || ctx.Err() != nil {
				t.Fatalf("invalid reply: %v", err)
			}
		})
	}
}

func TestClientCancelBlockedWrite(t *testing.T) {
	c, peer := clientPipe(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Call(ctx, "threads.send", nil, nil) }()
	var header [4]byte
	if _, err := io.ReadFull(peer, header[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("write did not stop")
	}
	if err := c.Call(t.Context(), "threads.list", nil, nil); err == nil {
		t.Fatal("reused a partially written stream")
	}
}
