package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOnlyLink(t *testing.T) {
	handler := New(noLink, func(*http.Request) string { return "" })

	for _, r := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/link", nil),
		httptest.NewRequest(http.MethodGet, "/status", nil),
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)

		if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s answered %d", r.Method, r.URL.Path, w.Code)
		}
	}
}

func noLink(context.Context, string, string) (int, string) { return 503, "off" }

func TestLink(t *testing.T) {
	var asked [2]string

	link := func(_ context.Context, nonce, principal string) (int, string) {
		asked = [2]string{nonce, principal}

		return 200, "Your code: ABCD-EFGH"
	}
	handler := New(link, func(*http.Request) string { return "user:42" })

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/link?for=NONCE", nil))

	if w.Code != 200 || w.Body.String() != "Your code: ABCD-EFGH" || asked != [2]string{"NONCE", "user:42"} {
		t.Errorf("answered %d %q, asked %v", w.Code, w.Body.String(), asked)
	}

	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("a link code may be cached")
	}
}
