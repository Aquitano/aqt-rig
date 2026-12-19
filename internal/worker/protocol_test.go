package worker

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestALabelFitsTheHubsRule(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		fits     bool
	}{
		{" review ", "review", true},
		{"  ", "", false},
		{"\uFEFF\u3000\u2028", "", false},
		{"\u0085", "\u0085", true},
		{strings.Repeat("a", 200), strings.Repeat("a", 200), true},
		{" " + strings.Repeat("a", 201), strings.Repeat("a", 200), false},
		{strings.Repeat("😀", 100), strings.Repeat("😀", 100), true},
		{strings.Repeat("😀", 101), strings.Repeat("😀", 100), false},
		{strings.Repeat("a", 199) + "  b", strings.Repeat("a", 199), false},
	} {
		if got, fits := label(tc.in); got != tc.want || fits != tc.fits {
			t.Errorf("label(%q) = %q, %v, want %q, %v", tc.in, got, fits, tc.want, tc.fits)
		}
	}
}

func TestARefusedRequestNamesTheHubsReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(rw, `{"error":"Invalid inventory.0.skills.0.name: Expected a value with a length of at least 1"}`)
	}))
	t.Cleanup(server.Close)
	err := client{url: server.URL}.post(t.Context(), "heartbeat", heartbeat{}, nil, 0)
	want := "heartbeat: 400 Bad Request: Invalid inventory.0.skills.0.name: Expected a value with a length of at least 1"
	if err == nil || err.Error() != want {
		t.Fatalf("error %v, want %q", err, want)
	}
}
