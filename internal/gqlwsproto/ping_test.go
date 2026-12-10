package gqlwsproto

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pingBlockSocket holds the first ping write until released, and records
// whether that write was still in progress when Serve returned.
type pingBlockSocket struct {
	*fakeSocket
	pingStarted chan struct{}
	release     chan struct{}
	once        sync.Once
	inFlight    atomic.Bool
}

func (s *pingBlockSocket) Write(ctx context.Context, data []byte) error {
	if strings.Contains(string(data), `"ping"`) {
		first := false
		s.once.Do(func() { first = true })
		if first {
			s.inFlight.Store(true)
			close(s.pingStarted)
			<-s.release
			s.inFlight.Store(false)
		}
	}
	return s.fakeSocket.Write(ctx, data)
}

// The drivers close the descriptor as soon as Serve returns (gqlfiber's WS
// says "By the time Serve returns it has waited out every writer"). The ping
// goroutine is a writer too, and it was not joined: Serve returned with a ping
// still inside Socket.Write, so the driver's Close raced a write on a library
// that does not serialize the two.
func TestServeWaitsForAPingInFlight(t *testing.T) {
	sock := &pingBlockSocket{fakeSocket: newFakeSocket(), pingStarted: make(chan struct{}), release: make(chan struct{})}
	sock.in <- []byte(initMsg)
	done := serveWith(sock, Config{InitTimeout: time.Minute, PingInterval: 5 * time.Millisecond, Exec: newPersistedExecutor(t)})
	<-sock.pingStarted
	// The client goes away: the read loop ends and Serve tears down.
	_ = sock.Close(1000, "bye")
	select {
	case <-done:
		t.Fatal("Serve returned while the ping goroutine was still inside Socket.Write")
	case <-time.After(100 * time.Millisecond):
	}
	close(sock.release)
	<-done
	if sock.inFlight.Load() {
		t.Fatal("ping write still in flight after Serve returned")
	}
}
