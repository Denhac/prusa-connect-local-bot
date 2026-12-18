package serverhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
	"github.com/denhac/prusa-connect-local-bot/internal/secret"
)

// grantServer is the grant routes of 0.1.0-beta.4 on one printer, behind a
// sign-in: GET, POST and DELETE /api/v1/grants/device/{id}.
type grantServer struct {
	mu     sync.Mutex
	grants []map[string]string // object, relation, subject
	calls  []string
}

func (f *grantServer) start(t *testing.T) *Blocks {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "tok"})
		_ = json.NewEncoder(w).Encode(map[string]any{"expires_at": time.Now().Add(7 * 24 * time.Hour)})
	})

	mux.HandleFunc("GET /api/v1/grants/device/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		if r.PathValue("id") != "p1" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"core.authz/ACCESS_DENIED"}`))

			return
		}

		_ = json.NewEncoder(w).Encode(map[string]any{"items": f.grants})
	})

	mux.HandleFunc("POST /api/v1/grants/device/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		f.calls = append(f.calls, "POST "+r.URL.Path)

		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)

		g := map[string]string{"object": "device:" + r.PathValue("id"), "relation": body["relation"], "subject": body["subject"]}
		if slices.ContainsFunc(f.grants, func(x map[string]string) bool { return x["relation"] == g["relation"] && x["subject"] == g["subject"] }) {
			_ = json.NewEncoder(w).Encode(g) // 200: already held

			return
		}

		f.grants = append(f.grants, g)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(g)
	})

	mux.HandleFunc("DELETE /api/v1/grants/device/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()

		q := r.URL.Query()
		f.calls = append(f.calls, "DELETE "+r.URL.Path+" "+q.Get("relation")+" "+q.Get("subject"))

		if len(q) != 2 {
			w.WriteHeader(http.StatusUnprocessableEntity) // the server refuses a parameter it does not publish

			return
		}

		f.grants = slices.DeleteFunc(f.grants, func(x map[string]string) bool {
			return x["relation"] == q.Get("relation") && x["subject"] == q.Get("subject")
		})
		w.WriteHeader(http.StatusNoContent)
	})

	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)

	session, err := New(s.URL, "slackbot", secret.New("right"), time.Now)
	if err != nil {
		t.Fatal(err)
	}

	return NewBlocks(session, "slackbot")
}

func TestBlocks(t *testing.T) {
	f := &grantServer{grants: []map[string]string{
		{"object": "device:p1", "relation": "blocked", "subject": "user:byhand"},
		{"object": "device:p1", "relation": "blocked", "subject": "group:eng#member"},
		{"object": "device:p1", "relation": "operator", "subject": "user:m2"},
	}}
	b := f.start(t)
	ctx := context.Background()

	got, err := b.Blocked(ctx, "p1")
	if err != nil || !slices.Equal(got, []string{"byhand"}) {
		t.Fatalf("Blocked = %v, %v; want the one account a block names", got, err)
	}

	wrote, err := b.Block(ctx, "p1", domain.Account{ID: "m1", Username: "member", Role: domain.RoleOperator})
	if err != nil || !wrote {
		t.Fatalf("Block(m1) = %v, %v", wrote, err)
	}

	wrote, err = b.Block(ctx, "p1", domain.Account{ID: "byhand", Username: "other", Role: domain.RoleOperator})
	if err != nil || wrote {
		t.Errorf("Block of a block already held = %v, %v; want false: it is not the bot's", wrote, err)
	}

	got, _ = b.Blocked(ctx, "p1")
	if !slices.Equal(got, []string{"byhand", "m1"}) {
		t.Errorf("after Block, Blocked = %v", got)
	}

	if err := b.Unblock(ctx, "p1", "m1"); err != nil {
		t.Fatalf("Unblock = %v", err)
	}

	if err := b.Unblock(ctx, "p1", "m1"); err != nil {
		t.Errorf("a second Unblock = %v; the server answers 204 either way", err)
	}

	got, _ = b.Blocked(ctx, "p1")
	if !slices.Equal(got, []string{"byhand"}) {
		t.Errorf("after Unblock, Blocked = %v", got)
	}

	if want := "DELETE /api/v1/grants/device/p1 blocked user:m1"; !slices.Contains(f.calls, want) {
		t.Errorf("calls %v, want %q", f.calls, want)
	}

	if _, err := b.Blocked(ctx, "other"); err == nil {
		t.Error("a refused read is not an error")
	}
}

// TestBlocksNeverAnAdmin refuses an admin's account and the bot's own before
// any call: the server would let the bot block another admin.
func TestBlocksNeverAnAdmin(t *testing.T) {
	f := &grantServer{}
	b := f.start(t)

	for _, a := range []domain.Account{
		{ID: "a1", Username: "boss", Role: domain.RoleAdmin},
		{ID: "bot", Username: "SlackBot", Role: domain.RoleOperator},
		{Username: "noid", Role: domain.RoleOperator},
	} {
		if _, err := b.Block(context.Background(), "p1", a); !errors.Is(err, domain.ErrAdminAccount) {
			t.Errorf("Block(%s) = %v, want ErrAdminAccount", a.Username, err)
		}
	}

	if len(f.calls) != 0 {
		t.Errorf("the server was called: %v", f.calls)
	}
}
