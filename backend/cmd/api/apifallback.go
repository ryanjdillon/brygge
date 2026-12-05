package main

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/brygge-klubb/brygge/internal/handlers"
)

// apiNotFound answers a path under /api that no route serves with a JSON 404
// in the shape of every other API error (BRY-707). Without it, chi answers
// /api/v1/<unknown> with a plain-text 404, and an /api path outside /api/v1
// falls through to the SPA, which answers index.html with 200.
func apiNotFound(w http.ResponseWriter, _ *http.Request) {
	handlers.Error(w, http.StatusNotFound, "not found")
}

// apiMethodNotAllowed answers a known /api path with a method that it does not
// serve with a JSON 405. A custom chi handler gets no list of the allowed
// methods, so the Allow header that RFC 9110 requires is found again from the
// route tree.
func apiMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	if allow := allowedMethods(r); len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ", "))
	}
	handlers.Error(w, http.StatusMethodNotAllowed, "method not allowed")
}

// allowMethods are the methods allowedMethods tries, in Allow-header order.
var allowMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
	http.MethodPatch, http.MethodDelete, http.MethodOptions,
}

// allowedMethods returns the methods for which the router that serves r has a
// route on r's path.
func allowedMethods(r *http.Request) []string {
	rctx := chi.RouteContext(r.Context())
	if rctx == nil || rctx.Routes == nil {
		return nil
	}
	path := r.URL.RawPath
	if path == "" {
		path = r.URL.Path
	}
	var allow []string
	for _, m := range allowMethods {
		if rctx.Routes.Match(chi.NewRouteContext(), m, path) {
			allow = append(allow, m)
		}
	}
	return allow
}
