package gqlfiber

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/syssam/graphql-go/ext/apq"
	"github.com/syssam/graphql-go/internal/httpreq"
	"github.com/syssam/graphql-go/transport/drain"
)

type ctxKey struct{}

// Fiber's own Ctx can never be cancelled, so the executor would have nothing
// to unwind an operation through. The derived context must cancel once the
// handler returns -- not on client disconnect, which Context() cannot see --
// while still carrying whatever an application put on the request context.
func TestRequestContextCancelsAndInheritsValues(t *testing.T) {
	var (
		got  context.Context
		done <-chan struct{}
	)
	app := fiber.New()
	app.Get("/graphql", func(c fiber.Ctx) error {
		c.SetContext(context.WithValue(context.Background(), ctxKey{}, "set-by-middleware"))

		ctx, cancel := requestContext(c)
		defer cancel()
		got, done = ctx, ctx.Done()

		if done == nil {
			t.Error("Done() = nil, want a cancellable context")
		}
		select {
		case <-done:
			t.Error("context cancelled before the handler returned")
		default:
		}
		return nil
	})

	if _, err := app.Test(httptest.NewRequest(http.MethodGet, "/graphql", nil)); err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	if v, _ := got.Value(ctxKey{}).(string); v != "set-by-middleware" {
		t.Errorf("Value = %q, want the value set with SetContext", v)
	}
	select {
	case <-done:
	default:
		t.Error("context still live after the handler returned; cancel did not run")
	}
}

func TestDefaultConfig(t *testing.T) {
	cfg := newConfig(HTTPOption.applyHTTP, nil)
	if cfg.maxBody != 1<<20 {
		t.Errorf("maxBody = %d, want 1 MiB", cfg.maxBody)
	}
	if cfg.batchMax != 0 {
		t.Errorf("batchMax = %d, want batching disabled", cfg.batchMax)
	}
	if !cfg.csrf {
		t.Error("csrf = false, want enabled")
	}
	if len(cfg.csrfHeaders) != len(httpreq.DefaultCSRFHeaders) {
		t.Errorf("csrfHeaders = %v, want %v", cfg.csrfHeaders, httpreq.DefaultCSRFHeaders)
	}
	if cfg.apq != nil {
		t.Error("apq is set, want disabled")
	}
	if cfg.keepAlive != 15*time.Second {
		t.Errorf("keepAlive = %v, want 15s", cfg.keepAlive)
	}
	if cfg.initTimeout != 10*time.Second {
		t.Errorf("initTimeout = %v, want 10s", cfg.initTimeout)
	}
	if cfg.pingInterval != 20*time.Second {
		t.Errorf("pingInterval = %v, want 20s", cfg.pingInterval)
	}
	if cfg.maxSubs != 100 {
		t.Errorf("maxSubs = %d, want 100", cfg.maxSubs)
	}
	if cfg.readLimit != 1<<20 {
		t.Errorf("readLimit = %d, want 1 MiB", cfg.readLimit)
	}
	if cfg.onConnect != nil {
		t.Error("onConnect is set, want nil")
	}
	if cfg.logger != slog.Default() {
		t.Error("logger is not slog.Default")
	}
}

// Each option reaches the config through every transport whose option type
// it satisfies; which transports those are is pinned at compile time by the
// declared types below and by TestAMismatchedOptionDoesNotCompile.
func TestOptionsOverrideDefaults(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	onConnect := func(ctx context.Context, _ []byte) (context.Context, error) { return ctx, nil }
	cache := apq.NewCache(1)
	d := drain.New()

	httpCfg := newConfig(HTTPOption.applyHTTP, []HTTPOption{
		WithMaxBodyBytes(7),
		WithBatching(3),
		WithCSRFPrevention(false, "X-Only"),
		WithPersistedQueries(cache),
		WithLogger(logger),
	})
	sseCfg := newConfig(SSEOption.applySSE, []SSEOption{
		WithMaxBodyBytes(7),
		WithCSRFPrevention(false, "X-Only"),
		WithPersistedQueries(cache),
		WithLogger(logger),
		WithKeepAlive(time.Second),
		WithMaxStreamAge(time.Minute),
		WithWriteTimeout(6 * time.Second),
		WithDrain(d),
	})
	wsCfg := newConfig(WSOption.applyWS, []WSOption{
		WithPersistedQueries(cache),
		WithLogger(logger),
		WithWriteTimeout(6 * time.Second),
		WithDrain(d),
		WithInitTimeout(2 * time.Second),
		WithPingInterval(3 * time.Second),
		WithMaxSubscriptions(4),
		WithReadLimit(5),
		WithOriginPatterns("example.com"),
		WithInsecureSkipOriginCheck(),
		WithOnConnect(onConnect),
		WithMaxConnectionAge(time.Hour, time.Minute),
		WithMaxConnectionIdle(8 * time.Second),
	})

	for name, cfg := range map[string]*config{"New": httpCfg, "SSE": sseCfg} {
		if cfg.maxBody != 7 || cfg.csrf || len(cfg.csrfHeaders) != 1 || cfg.csrfHeaders[0] != "X-Only" {
			t.Errorf("%s: maxBody %d, csrf %v %v; want 7, false [X-Only]", name, cfg.maxBody, cfg.csrf, cfg.csrfHeaders)
		}
	}
	for name, cfg := range map[string]*config{"New": httpCfg, "SSE": sseCfg, "WS": wsCfg} {
		if cfg.apq != cache || cfg.logger != logger {
			t.Errorf("%s: apq or logger not applied", name)
		}
	}
	for name, cfg := range map[string]*config{"SSE": sseCfg, "WS": wsCfg} {
		if cfg.writeTimeout != 6*time.Second || cfg.drain != d {
			t.Errorf("%s: writeTimeout %v, drain %p; want 6s, %p", name, cfg.writeTimeout, cfg.drain, d)
		}
	}
	if httpCfg.batchMax != 3 {
		t.Errorf("New: batchMax = %d, want 3", httpCfg.batchMax)
	}
	if sseCfg.keepAlive != time.Second || sseCfg.maxStreamAge != time.Minute {
		t.Errorf("SSE: keepAlive %v, maxStreamAge %v; want 1s, 1m", sseCfg.keepAlive, sseCfg.maxStreamAge)
	}
	if wsCfg.initTimeout != 2*time.Second || wsCfg.pingInterval != 3*time.Second ||
		wsCfg.maxSubs != 4 || wsCfg.readLimit != 5 || wsCfg.onConnect == nil ||
		len(wsCfg.originPatterns) != 1 || !wsCfg.insecureSkipOrigin ||
		wsCfg.maxAge != time.Hour || wsCfg.maxAgeGrace != time.Minute || wsCfg.maxIdle != 8*time.Second {
		t.Errorf("WS: config = %+v, want every WebSocket option applied", wsCfg)
	}
}

// A zero shared option is the only kind a caller can write by hand.
func TestAZeroSharedOptionDoesNothing(t *testing.T) {
	want := newConfig(HTTPOption.applyHTTP, nil)
	got := newConfig(HTTPOption.applyHTTP, []HTTPOption{RequestOption{}, CommonOption{}})
	if got.maxBody != want.maxBody || got.csrf != want.csrf || got.logger != want.logger {
		t.Errorf("a zero option changed the config: %+v", got)
	}
	_ = newConfig(SSEOption.applySSE, []SSEOption{RequestOption{}, StreamOption{}, CommonOption{}})
	_ = newConfig(WSOption.applyWS, []WSOption{StreamOption{}, CommonOption{}})
}
