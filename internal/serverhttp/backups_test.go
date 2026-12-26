package serverhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
	"github.com/denhac/prusa-connect-local-bot/internal/secret"
)

// slowBackups is a server that keeps one backup and makes another with
// create. finish puts the new one in its list.
func slowBackups(t *testing.T, create func(w http.ResponseWriter, finish func())) *Backups {
	t.Helper()

	var done atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "tok"})
		_ = json.NewEncoder(w).Encode(map[string]any{"expires_at": time.Now().Add(7 * 24 * time.Hour)})
	})
	mux.HandleFunc("GET /api/v1/server/backups", func(w http.ResponseWriter, _ *http.Request) {
		list := `[{"id":"old","files":[{"size":1}]}]`
		if done.Load() {
			list = `[{"id":"new","files":[{"size":7}]},{"id":"old","files":[{"size":1}]}]`
		}

		_, _ = w.Write([]byte(list))
	})
	mux.HandleFunc("POST /api/v1/server/backups", func(w http.ResponseWriter, _ *http.Request) {
		create(w, func() { done.Store(true) })
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	session, err := New(server.URL, "slackbot", secret.New("pw"), time.Now)
	if err != nil {
		t.Fatal(err)
	}

	b := NewBackups(session)
	b.lookAgain = 10 * time.Millisecond

	return b
}

// TestBackupOutlastsAnOrdinaryRequest waits for a backup past the time any
// other request gets.
func TestBackupOutlastsAnOrdinaryRequest(t *testing.T) {
	b := slowBackups(t, func(w http.ResponseWriter, finish func()) {
		time.Sleep(600 * time.Millisecond)
		finish()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"new","files":[{"size":7}]}`))
	})
	b.session.http.Timeout = 300 * time.Millisecond

	if made, err := b.Create(context.Background()); err != nil || made.ID != "new" {
		t.Errorf("Create = %+v, %v", made, err)
	}
}

// TestBackupWithItsAnswerLost finds the backup in the server's list when the
// connection closes with no answer, also when it finishes only later, and
// gives up when ctx ends.
func TestBackupWithItsAnswerLost(t *testing.T) {
	for name, after := range map[string]time.Duration{"finished": 0, "still going": 50 * time.Millisecond} {
		b := slowBackups(t, func(_ http.ResponseWriter, finish func()) {
			time.AfterFunc(after, finish)
			panic(http.ErrAbortHandler)
		})

		if made, err := b.Create(context.Background()); err != nil || made.ID != "new" || made.Size != 7 {
			t.Errorf("%s: Create = %+v, %v", name, made, err)
		}
	}

	never := slowBackups(t, func(http.ResponseWriter, func()) { panic(http.ErrAbortHandler) })

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	if made, err := never.Create(ctx); err == nil {
		t.Errorf("a backup that was never made: %+v", made)
	}
}

// TestBackupRefusals tells the server's own time limit from its other
// refusals.
func TestBackupRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		slow   bool
		off    bool
	}{
		"out of time while it copied": {status: http.StatusGatewayTimeout, body: `{"code":"core.internal/REQUEST_TIMED_OUT"}`, slow: true},
		"out of time while it checked": {status: http.StatusConflict, slow: true, body: `{"code":"core.resource/UPGRADE_CONFLICT",` +
			`"detail":"resource-history: upgrade: backup integrity check failed: run SQLite integrity check: context deadline exceeded"}`},
		"an update is running": {status: http.StatusConflict, body: `{"code":"core.resource/UPGRADE_CONFLICT","detail":"another transaction is active"}`},
		"backups are off":      {status: http.StatusNotFound, off: true},
	} {
		b := slowBackups(t, func(w http.ResponseWriter, _ func()) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		})

		_, err := b.Create(context.Background())
		if err == nil || errors.Is(err, domain.ErrBackupTooSlow) != c.slow || errors.Is(err, domain.ErrBackupsOff) != c.off {
			t.Errorf("%s: %v", name, err)
		}

		if c.status == http.StatusConflict && !strings.Contains(err.Error(), "UPGRADE_CONFLICT") {
			t.Errorf("%s: the log would not say the server's code: %v", name, err)
		}
	}
}
