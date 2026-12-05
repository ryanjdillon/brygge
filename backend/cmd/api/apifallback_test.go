package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/brygge-klubb/brygge/internal/auth"
)

// assertJSONError fails unless rec is status with the API error shape
// {"error": msg}.
func assertJSONError(t *testing.T, code int, ct, body string, status int, msg string) {
	t.Helper()
	if code != status {
		t.Fatalf("status = %d (%s), want %d", code, body, status)
	}
	if !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", ct)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("body %q is not JSON: %v", body, err)
	}
	if got["error"] != msg {
		t.Fatalf("error = %v, want %q", got["error"], msg)
	}
}

// An unknown /api path answers a JSON 404 and a known one with the wrong
// method a JSON 405 with Allow, never chi's plain text or the SPA's
// index.html (BRY-707). The SPA is mounted, as in production, so a path that
// escaped the /api routes would show up as a 200 text/html answer.
func TestAPIUnknownPathsAnswerJSON(t *testing.T) {
	r := inertRouter(t, auth.NewSessionService(nil), nil)
	serveFrontend(r, fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>spa</title>")},
	})

	notFound := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/no-such-route"},
		{http.MethodGet, "/api/v1/auth/no-such-route"},
		{http.MethodGet, "/api/v1/map/no-such-route"},
		{http.MethodPost, "/api/v1/no-such-route"},
		{http.MethodGet, "/api"},
		{http.MethodGet, "/api/"},
		{http.MethodGet, "/api/v2/members"},
		{http.MethodGet, "/api/v1x"},
		{http.MethodPost, "/api/v2/members"},
		{http.MethodDelete, "/api/anything"},
	}
	for _, tc := range notFound {
		t.Run("404/"+tc.method+" "+tc.path, func(t *testing.T) {
			rec := serveWith(r, tc.method, tc.path, nil)
			assertJSONError(t, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String(), http.StatusNotFound, "not found")
		})
	}

	methodNotAllowed := []struct{ method, path, allow string }{
		{http.MethodDelete, "/api/v1/features", "GET"},
		{http.MethodPut, "/api/v1/health", "GET"},
		{http.MethodGet, "/api/v1/auth/magic-link", "POST"},
		{http.MethodDelete, "/api/v1/auth/verify", "GET, POST"},
	}
	for _, tc := range methodNotAllowed {
		t.Run("405/"+tc.method+" "+tc.path, func(t *testing.T) {
			rec := serveWith(r, tc.method, tc.path, nil)
			assertJSONError(t, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String(), http.StatusMethodNotAllowed, "method not allowed")
			if got := rec.Header().Get("Allow"); got != tc.allow {
				t.Errorf("Allow = %q, want %q", got, tc.allow)
			}
		})
	}

	// The SPA keeps its own routes, including paths that only start with
	// "api" as a word.
	for _, path := range []string{"/", "/portal/bookings", "/apiary"} {
		t.Run("spa/"+path, func(t *testing.T) {
			rec := serveWith(r, http.MethodGet, path, nil)
			if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
				t.Fatalf("%s: %d %q, want 200 text/html", path, rec.Code, rec.Header().Get("Content-Type"))
			}
		})
	}
}
