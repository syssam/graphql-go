package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// -out, -pkg, -model and the two input flags describe a generate without a
// config. Beside one they were ignored without a word, and the config's
// output written instead of what the command line named.
func TestFlagModeFlagsBesideAConfigAreRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "schema.graphql"), []byte("type Query { a: Int }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "gqlc.yaml")
	if err := os.WriteFile(cfg, []byte("schema: [schema.graphql]\noutput: graph\npackage: example/graph\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{
		{"-out", filepath.Join(dir, "other")},
		{"-pkg", "x/y"},
		{"-model", "A=b.C"},
		{"-nullable-input-omittable"},
		{"-zero-for-null-inputs"},
	} {
		err := runTo(append([]string{"-config", cfg}, extra...), &bytes.Buffer{}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), extra[0]) {
			t.Errorf("%v beside -config: err = %v, want a refusal naming %s", extra, err, extra[0])
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "graph", "schema.go")); err == nil {
		t.Error("the config's output was written beside a refused flag")
	}
	// Positive control: the config alone still generates.
	if err := runTo([]string{"-config", cfg}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("-config alone: %v", err)
	}
}

// The FlagSet prints a parse error and the usage itself; returning that
// error for main to print put the message on stderr twice.
func TestAFlagParseErrorIsPrintedOnce(t *testing.T) {
	var stderr bytes.Buffer
	err := runTo([]string{"-nosuchflag"}, &bytes.Buffer{}, &stderr)
	if !errors.Is(err, errFlags) {
		t.Fatalf("err = %v, want errFlags, which main does not print", err)
	}
	if n := strings.Count(stderr.String(), "flag provided but not defined: -nosuchflag"); n != 1 {
		t.Errorf("the FlagSet printed the reason %d times, want 1", n)
	}
	if exitCode(err) != 2 {
		t.Errorf("exit code %d, want 2", exitCode(err))
	}
}
