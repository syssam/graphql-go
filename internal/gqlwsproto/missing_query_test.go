package gqlwsproto

import (
	"testing"
	"time"

	"github.com/syssam/graphql-go/internal/httpreq"
)

// A subscribe whose payload is null, or names no query, became an empty query
// and reached the executor, which answered "Must provide operation name if
// query contains multiple operations" -- an error about something the client
// never sent. The HTTP handlers refuse the same request as a missing query,
// and so does this, as a terminal error for that id that leaves the
// connection open.
func TestSubscribeWithoutAQueryIsAMissingQuery(t *testing.T) {
	for _, tc := range []struct{ name, msg string }{
		{"null payload", `{"id":"a","type":"subscribe","payload":null}`},
		{"empty payload", `{"id":"a","type":"subscribe","payload":{}}`},
		{"empty query", `{"id":"a","type":"subscribe","payload":{"query":""}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := newFakeSocket()
			sock.in <- []byte(initMsg)
			sock.in <- []byte(tc.msg)
			sock.in <- []byte(`{"id":"b","type":"subscribe","payload":{"query":"{ hello }"}}`)
			done := serveWith(sock, Config{InitTimeout: time.Minute, Exec: newPersistedExecutor(t)})
			deadline := time.Now().Add(5 * time.Second)
			for !wrote(sock, `"world"`) && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			_ = sock.Close(1000, "done")
			<-done

			if !wrote(sock, `{"id":"a","type":"error","payload":[{"message":"request is missing the \"query\" member."}]}`) {
				sock.mu.Lock()
				for _, b := range sock.out {
					t.Logf("out: %s", b)
				}
				sock.mu.Unlock()
				t.Fatal("want a missing-query error for id a")
			}
			if wrote(sock, "Must provide operation name") {
				t.Error("the empty query reached the executor")
			}
			// The connection survives: the next operation still runs.
			if !wrote(sock, `"world"`) {
				t.Errorf("types = %v, want the following query answered", sock.types())
			}
		})
	}
}

// This package words the refusal itself rather than import httpreq; the copy
// is held to the original here, as the fallback bodies are.
func TestTheMissingQueryIsTheHTTPHandlers(t *testing.T) {
	if errMissingQuery != httpreq.ErrMissingQuery.Error() {
		t.Errorf("errMissingQuery = %q, want httpreq.ErrMissingQuery, %q", errMissingQuery, httpreq.ErrMissingQuery)
	}
}
