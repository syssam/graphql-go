package gqlfiber

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// The point of three option types is that an option a transport ignores does
// not compile there, which no test inside this package can observe: it would
// not compile either. So a consumer module is written to a temporary
// directory, replacing this repository with the working tree, and built.
func TestAMismatchedOptionDoesNotCompile(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("skipping go build subprocess")
	}
	dir := writeOptionModule(t)

	// Every option on every transport that claims it. Without this control a
	// broken module setup would fail the bad package too and pass the test.
	writeFile(t, filepath.Join(dir, "good", "good.go"), `package good

import (
	"log/slog"
	"time"

	graphql "github.com/syssam/graphql-go"
	"github.com/syssam/graphql-go/ext/apq"
	"github.com/syssam/graphql-go/transport/drain"
	"github.com/syssam/graphql-go/transport/gqlfiber"
)

func Handlers(exec *graphql.Executor, d *drain.Drain) {
	cache := apq.NewCache(1)
	_ = gqlfiber.New(exec,
		gqlfiber.WithMaxBodyBytes(1),
		gqlfiber.WithBatching(1),
		gqlfiber.WithCSRFPrevention(true),
		gqlfiber.WithPersistedQueries(cache),
		gqlfiber.WithLogger(slog.Default()),
	)
	_ = gqlfiber.SSE(exec,
		gqlfiber.WithMaxBodyBytes(1),
		gqlfiber.WithCSRFPrevention(true),
		gqlfiber.WithPersistedQueries(cache),
		gqlfiber.WithLogger(slog.Default()),
		gqlfiber.WithKeepAlive(time.Second),
		gqlfiber.WithMaxStreamAge(time.Second),
		gqlfiber.WithWriteTimeout(time.Second),
		gqlfiber.WithDrain(d),
	)
	_ = gqlfiber.WS(exec,
		gqlfiber.WithPersistedQueries(cache),
		gqlfiber.WithLogger(slog.Default()),
		gqlfiber.WithWriteTimeout(time.Second),
		gqlfiber.WithDrain(d),
		gqlfiber.WithInitTimeout(time.Second),
		gqlfiber.WithPingInterval(time.Second),
		gqlfiber.WithMaxSubscriptions(1),
		gqlfiber.WithReadLimit(1),
		gqlfiber.WithOriginPatterns("x"),
		gqlfiber.WithInsecureSkipOriginCheck(),
		gqlfiber.WithOnConnect(nil),
		gqlfiber.WithMaxConnectionAge(time.Second, 0),
		gqlfiber.WithMaxConnectionIdle(time.Second),
	)
}
`)
	if out, err := goCmd(dir, "build", "./good").CombinedOutput(); err != nil {
		t.Fatalf("the control package does not build: %v\n%s", err, out)
	}

	writeFile(t, filepath.Join(dir, "bad", "bad.go"), `package bad

import (
	"time"

	graphql "github.com/syssam/graphql-go"
	"github.com/syssam/graphql-go/transport/drain"
	"github.com/syssam/graphql-go/transport/gqlfiber"
)

func Handlers(exec *graphql.Executor, d *drain.Drain) {
	_ = gqlfiber.New(exec, gqlfiber.WithPingInterval(time.Second))
	_ = gqlfiber.New(exec, gqlfiber.WithDrain(d))
	_ = gqlfiber.SSE(exec, gqlfiber.WithBatching(2))
	_ = gqlfiber.WS(exec, gqlfiber.WithKeepAlive(time.Second))
	_ = gqlfiber.WS(exec, gqlfiber.WithMaxBodyBytes(1))
}
`)
	// -gcflags=-e reports every type error, where go vet stops at the first.
	out, err := goCmd(dir, "build", "-gcflags=-e", "./bad").CombinedOutput()
	if err == nil {
		t.Fatalf("a mismatched option compiled:\n%s", out)
	}
	for _, want := range []struct{ line, iface, method string }{
		{"12", "HTTPOption", "applyHTTP"},
		{"13", "HTTPOption", "applyHTTP"},
		{"14", "SSEOption", "applySSE"},
		{"15", "WSOption", "applyWS"},
		{"16", "WSOption", "applyWS"},
	} {
		re := regexp.MustCompile(`bad\.go:` + want.line + `:\d+: .*does not implement gqlfiber\.` +
			want.iface + ` \(missing method ` + want.method + `\)`)
		if !re.Match(out) {
			t.Errorf("line %s: want a type error naming %s, got:\n%s", want.line, want.iface, out)
		}
	}
}

// writeOptionModule writes a module that requires this one, and the root
// module it requires, through replace directives to the working tree. It
// carries this module's own requirements and go.sum, so the build needs no
// network; its replaces are relative to this directory, so each is made
// absolute.
func writeOptionModule(t *testing.T) string {
	t.Helper()
	_, thisFile, _, _ := runtime.Caller(0)
	here := filepath.Dir(thisFile)
	mod, err := os.ReadFile(filepath.Join(here, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for line := range strings.Lines(string(mod)) {
		switch path, rel, isReplace := strings.Cut(strings.TrimPrefix(line, "replace "), " => "); {
		case strings.HasPrefix(line, "module "):
			b.WriteString("module optioncheck\n")
		case strings.HasPrefix(line, "replace ") && isReplace:
			b.WriteString("replace " + path + " => " + filepath.ToSlash(filepath.Join(here, strings.TrimSpace(rel))) + "\n")
		default:
			b.WriteString(line)
		}
	}
	b.WriteString("\nrequire github.com/syssam/graphql-go/transport/gqlfiber v0.0.0\n")
	b.WriteString("\nreplace github.com/syssam/graphql-go/transport/gqlfiber => " + filepath.ToSlash(here) + "\n")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), b.String())
	sum, err := os.ReadFile(filepath.Join(here, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "go.sum"), string(sum))
	return dir
}

func goCmd(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "GOPROXY=off")
	return cmd
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
