package session

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/hangarbay/chunk/internal/testkit"
)

func TestRevokeCutsStreamAndRefusesRebind(t *testing.T) {
	c := newStub(testkit.SocketPath(t, "rev.sock"))
	var last Binding
	var mu sync.Mutex
	srv, err := NewServer(c, func(b Binding) {
		mu.Lock()
		last = b
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	defer srv.Close()
	client := clientFor(c.Row().Socket, 900)
	defer client.Close()
	if _, err := client.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, err := client.Events(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	srv.Revoke(900)
	deadline := time.Now().Add(2 * time.Second)
	streamDone := false
	for time.Now().Before(deadline) && !streamDone {
		select {
		case _, open := <-events:
			if !open {
				streamDone = true
			}
		default:
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !streamDone {
		t.Fatal("revoked bridge kept its event stream")
	}
	if _, err := client.Handshake(context.Background()); err == nil {
		t.Fatal("revoked bridge was allowed to re-handshake")
	} else if op, ok := AsOpError(err); !ok || op.Kind != ErrSessionHeld {
		t.Fatalf("re-handshake error = %v, want session_held", err)
	}
	if _, err := client.Events(context.Background()); err == nil {
		t.Fatal("revoked bridge was allowed to re-subscribe events")
	}
	mu.Lock()
	binding := last
	mu.Unlock()
	if binding.Bound {
		t.Fatalf("session still reports the revoked bridge bound: %+v", binding)
	}
	// an explicit connect lifts the hold
	srv.Unblock(900)
	if _, err := client.Handshake(context.Background()); err != nil {
		t.Fatalf("handshake after unblock: %v", err)
	}
}
