package serverhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
	"github.com/denhac/prusa-connect-local-bot/internal/secret"
)

// TestRunningTransfers reads the list as 0.1.0-beta.4 answers it to an admin:
// a person's transfer, a module's own, and one whose sender the server left
// out because the account may not see audit.
func TestRunningTransfers(t *testing.T) {
	status := http.StatusOK

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "tok"})
		_ = json.NewEncoder(w).Encode(map[string]any{"expires_at": time.Now().Add(24 * time.Hour)})
	})
	mux.HandleFunc("GET /api/v1/transfers", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)

			return
		}

		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"items":[
			{"transfer_id":"t1","storage":"local","source":"models/bracket.bgcode","path":"usb/parts/bracket.bgcode",
			 "bytes_total":4182016,"bytes_sent":1048576,"state":"sending","started_at":"2026-12-24T19:00:00Z",
			 "device_id":"dev-a","printer_name":"MK4S-1","mine":false,"started_by":"user:m1","can_stop":true},
			{"transfer_id":"t2","path":"usb/hook.bgcode","device_id":"dev-b","started_by":"sink:queue"},
			{"transfer_id":"t3","path":"usb/clip.bgcode","device_id":"dev-c"}]}`))
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	s, err := New(srv.URL, "slackbot", secret.New("right"), time.Now)
	if err != nil {
		t.Fatal(err)
	}

	got, err := NewTransfers(s).Running(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	want := []domain.Transfer{
		{ID: "t1", Device: "dev-a", Place: domain.Place{Folder: "usb/parts", Name: "bracket.bgcode"}, By: "m1"},
		{ID: "t2", Device: "dev-b", Place: domain.Place{Folder: "usb", Name: "hook.bgcode"}},
		{ID: "t3", Device: "dev-c", Place: domain.Place{Folder: "usb", Name: "clip.bgcode"}},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Running = %+v, want %+v", got, want)
	}

	status = http.StatusBadGateway
	if _, err := NewTransfers(s).Running(context.Background()); err == nil {
		t.Error("502 gave a list")
	}
}
