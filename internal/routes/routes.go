// Package routes is the module's HTTP surface on the server, reached at
// /api/v1/modules/<namespace>/... . The host authorizes every request before
// it arrives here: a GET needs view_resource on the module's instance.
//
// openapi.json at the repository root describes them, and the host refuses to
// start a module whose routes it does not describe.
package routes

import (
	"context"
	"net/http"
)

// LinkPage answers GET /link: the status and the page's text, for a
// signed-in principal and the nonce in ?for=.
type LinkPage func(ctx context.Context, nonce, principal string) (int, string)

// New is the module's routes. principalOf is who the host authorized for a
// request (routesapi.PrincipalOf).
func New(link LinkPage, principalOf func(*http.Request) string) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /link", func(w http.ResponseWriter, r *http.Request) {
		status, page := link(r.Context(), r.URL.Query().Get("for"), principalOf(r))

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(page))
	})

	return mux
}
