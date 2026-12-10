package transport_test

import (
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/syssam/graphql-go/transport/gqlfiber"
	"github.com/syssam/graphql-go/transport/gqlhttp"
	"github.com/syssam/graphql-go/transport/gqlsse"
)

// The three DefaultCSRFHeaders variables were one backing array shared with
// every transport and with every handler built from them, so one assignment
// to an element of gqlhttp's list changed the CSRF check of gqlsse and gqlfiber
// handlers already serving. Each package now holds its own copy and each
// handler copies it when it is built.
func TestChangingADefaultCSRFListReachesNoBuiltHandler(t *testing.T) {
	servers := newEquivServers(t, nil, nil, nil)
	saved := slices.Clone(gqlhttp.DefaultCSRFHeaders)
	t.Cleanup(func() { copy(gqlhttp.DefaultCSRFHeaders, saved) })
	for i := range gqlhttp.DefaultCSRFHeaders {
		gqlhttp.DefaultCSRFHeaders[i] = "X-Nothing-Sends-This"
	}
	if slices.Equal(gqlsse.DefaultCSRFHeaders, gqlhttp.DefaultCSRFHeaders) ||
		slices.Equal(gqlfiber.DefaultCSRFHeaders, gqlhttp.DefaultCSRFHeaders) {
		t.Error("another transport's DefaultCSRFHeaders changed with gqlhttp's")
	}
	assertEqualAcross(t, servers, httpFamily, http.MethodGet,
		"/graphql?query="+url.QueryEscape("{ hello }"),
		map[string]string{"Accept": "application/json", saved[0]: "1"},
		"", http.StatusOK, `{"data":{"hello":"world"}}`)
}
