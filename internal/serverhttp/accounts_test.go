package serverhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
	"github.com/denhac/prusa-connect-local-bot/internal/secret"
)

// accountServer is the account routes of 0.1.0-beta.2, behind a sign-in.
type accountServer struct {
	mu        sync.Mutex
	accounts  map[string]map[string]any
	passwords map[string]string
	calls     []string
	fail5xx   int
	session   *Session
}

func (f *accountServer) start(t *testing.T) *Accounts {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "tok"})
		_ = json.NewEncoder(w).Encode(map[string]any{"expires_at": time.Now().Add(7 * 24 * time.Hour)})
	})

	record := func(r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
	}

	mux.HandleFunc("GET /api/v1/auth/accounts", func(w http.ResponseWriter, r *http.Request) {
		items := []map[string]any{}
		for _, a := range f.accounts {
			items = append(items, a)
		}

		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	})
	mux.HandleFunc("POST /api/v1/auth/accounts", func(w http.ResponseWriter, r *http.Request) {
		record(r)

		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)

		for _, a := range f.accounts {
			if a["username"] == body["username"] {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"code":"core.validation/ACCOUNT_EXISTS"}`))

				return
			}
		}

		if body["role"] != "operator" {
			t.Errorf("created with role %q", body["role"])
		}

		a := map[string]any{"id": "new1", "username": body["username"], "display_name": body["display_name"],
			"created_at": time.Now(), "subject": "user:new1"}
		f.accounts["new1"] = a
		f.passwords["new1"] = body["password"]

		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(a)
	})
	mux.HandleFunc("POST /api/v1/auth/accounts/{id}/password", func(w http.ResponseWriter, r *http.Request) {
		record(r)

		if f.fail5xx > 0 {
			f.fail5xx--
			w.WriteHeader(http.StatusInternalServerError)

			return
		}

		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.passwords[r.PathValue("id")] = body["new_password"]

		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /api/v1/auth/accounts/{id}/role", func(w http.ResponseWriter, r *http.Request) {
		record(r)

		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.accounts[r.PathValue("id")]["role"] = body["role"]

		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /api/v1/auth/accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		delete(f.accounts, r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/v1/server/backups", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"format":1,"id":"backup-20261126T170000Z","created_at":"2026-11-26T17:00:00Z",` +
			`"files":[{"name":"config","size":1000},{"name":"host","size":2500}]}`))
	})
	mux.HandleFunc("GET /api/v1/server/backups", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"backup-20261126T170000Z","created_at":"2026-11-26T17:00:00Z","files":[{"size":7}]}]`))
	})
	// The command records, as beta.2 answers an admin: c1 sent by a person,
	// c2 by an app token, c3 by nobody the record names. c6 to c9 are starts
	// that ended otherwise.
	mux.HandleFunc("GET /api/v1/commands/{id}", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("id") {
		case "c1":
			_, _ = w.Write([]byte(`{"command_id":"c1","verb":"core.command.start_print","status":"succeeded",` +
				`"requested_at":"2026-12-24T19:00:00Z","auth_type":"user","auth_id":"m1"}`))
		case "c2":
			_, _ = w.Write([]byte(`{"command_id":"c2","verb":"core.command.start_print","auth_type":"token","auth_id":"t9"}`))
		case "c3":
			_, _ = w.Write([]byte(`{"command_id":"c3","verb":"core.command.start_print"}`))
		case "c6", "c7", "c8", "c9":
			_, _ = w.Write([]byte(`{"command_id":"x","auth_type":"user","auth_id":"m1",` + map[string]string{
				"c6": `"status":"refused"}`, "c7": `"status":"failed"}`, "c8": `"status":"unauthorized"}`,
				"c9": `"status":"failed","outcome_unknown":true}`,
			}[r.PathValue("id")]))
		case "c5":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":"core.internal/BROKEN"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"core.validation/RESOURCE_NOT_FOUND"}`))
		}
	})
	mux.HandleFunc("GET /api/v1/grants/subject/{subject}/direct", func(w http.ResponseWriter, r *http.Request) {
		record(r)

		items := []map[string]string{}
		if r.PathValue("subject") == "user:m1" {
			items = append(items, map[string]string{"object": "device:xl", "relation": "operator", "subject": "user:m1"})
		}

		_ = json.NewEncoder(w).Encode(map[string]any{"subject": r.PathValue("subject"), "items": items})
	})

	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)

	session, err := New(s.URL, "slackbot", secret.New("right"), time.Now)
	if err != nil {
		t.Fatal(err)
	}

	f.session = session

	return NewAccounts(session, "slackbot")
}

func newAccountServer() *accountServer {
	return &accountServer{
		passwords: map[string]string{},
		accounts: map[string]map[string]any{
			"m1":  {"id": "m1", "username": "member", "role": "operator"},
			"a1":  {"id": "a1", "username": "boss", "role": "admin"},
			"bot": {"id": "bot", "username": "slackbot", "role": "admin"},
		},
	}
}

func TestCreateAndList(t *testing.T) {
	f := newAccountServer()
	a := f.start(t)
	ctx := context.Background()

	made, err := a.Create(ctx, "example.user", "Example User", "pw-123456789")
	if err != nil || made.ID != "new1" || made.Role != domain.RoleOperator || f.passwords["new1"] != "pw-123456789" {
		t.Fatalf("Create = %+v, %v", made, err)
	}

	if _, err := a.Create(ctx, "member", "x", "pw-123456789"); !errors.Is(err, domain.ErrNameTaken) {
		t.Errorf("a taken name: %v", err)
	}

	list, err := a.List(ctx)
	if err != nil || len(list) != 4 {
		t.Errorf("List = %v, %v", list, err)
	}
}

// TestNeverTouchesAdmins refuses every change to an admin or the bot itself,
// before anything is sent.
func TestNeverTouchesAdmins(t *testing.T) {
	f := newAccountServer()
	a := f.start(t)
	ctx := context.Background()

	for _, id := range []string{"a1", "bot"} {
		for name, err := range map[string]error{
			"password": a.SetPassword(ctx, id, "pw-123456789"),
			"role":     a.SetRole(ctx, id, domain.RoleViewer),
			"delete":   a.Delete(ctx, id),
		} {
			if !errors.Is(err, domain.ErrAdminAccount) {
				t.Errorf("%s of %s: %v", name, id, err)
			}
		}
	}

	if err := a.SetRole(ctx, "m1", domain.RoleAdmin); err == nil {
		t.Error("the bot wrote admin")
	}

	if len(f.calls) != 0 {
		t.Errorf("the server got %v", f.calls)
	}
}

func TestChanges(t *testing.T) {
	f := newAccountServer()
	a := f.start(t)
	ctx := context.Background()

	if err := a.SetRole(ctx, "m1", domain.RoleViewer); err != nil || f.accounts["m1"]["role"] != "viewer" {
		t.Errorf("SetRole: %v, %v", err, f.accounts["m1"])
	}

	f.fail5xx = 1
	if err := a.SetPassword(ctx, "m1", "pw-new-123456"); err != nil || f.passwords["m1"] != "pw-new-123456" {
		t.Errorf("SetPassword after a 500: %v", err)
	}

	if err := a.Delete(ctx, "m1"); err != nil || f.accounts["m1"] != nil {
		t.Errorf("Delete: %v", err)
	}

	if err := a.Delete(ctx, "m1"); err != nil {
		t.Errorf("deleting a deleted account: %v", err)
	}
}

// TestDirectGrants reads the grants written for one account on single printers.
func TestDirectGrants(t *testing.T) {
	f := newAccountServer()
	a := f.start(t)

	got, err := a.DirectGrants(context.Background(), "m1")
	if err != nil || len(got) != 1 || got[0] != "operator on device:xl" {
		t.Errorf("DirectGrants(m1) = %v, %v", got, err)
	}

	got, err = a.DirectGrants(context.Background(), "new1")
	if err != nil || len(got) != 0 {
		t.Errorf("DirectGrants(new1) = %v, %v", got, err)
	}
}

// TestMakeAdminAndUnadmin writes admin only on an operator account, takes it
// away only as operator or viewer, and never touches the bot's own account.
func TestMakeAdminAndUnadmin(t *testing.T) {
	f := newAccountServer()
	a := f.start(t)
	ctx := context.Background()

	if err := a.MakeAdmin(ctx, "m1"); err != nil || f.accounts["m1"]["role"] != "admin" {
		t.Fatalf("MakeAdmin(m1) = %v; role %v", err, f.accounts["m1"]["role"])
	}

	if err := a.SetRole(ctx, "m1", domain.RoleViewer); !errors.Is(err, domain.ErrAdminAccount) {
		t.Errorf("SetRole on the new admin = %v; it must still refuse", err)
	}

	if err := a.Unadmin(ctx, "m1", domain.RoleAdmin); err == nil {
		t.Error("Unadmin wrote admin")
	}

	if err := a.Unadmin(ctx, "m1", domain.RoleViewer); err != nil || f.accounts["m1"]["role"] != "viewer" {
		t.Errorf("Unadmin(m1) = %v; role %v", err, f.accounts["m1"]["role"])
	}

	if err := a.MakeAdmin(ctx, "m1"); err == nil {
		t.Error("MakeAdmin took a viewer account")
	}

	f.calls = nil

	if err := a.MakeAdmin(ctx, "bot"); err == nil {
		t.Error("MakeAdmin took the bot's own account")
	}

	if err := a.Unadmin(ctx, "bot", domain.RoleViewer); !errors.Is(err, domain.ErrAdminAccount) {
		t.Errorf("Unadmin(bot) = %v", err)
	}

	if len(f.calls) != 0 {
		t.Errorf("sent %v for the bot's own account", f.calls)
	}
}

// TestBackups makes a backup and lists the kept ones, adding up file sizes.
func TestBackups(t *testing.T) {
	f := newAccountServer()
	f.start(t)
	b := NewBackups(f.session)

	made, err := b.Create(context.Background())
	if err != nil || made.ID != "backup-20261126T170000Z" || made.Files != 2 || made.Size != 3500 {
		t.Fatalf("Create = %+v, %v", made, err)
	}

	list, err := b.List(context.Background())
	if err != nil || len(list) != 1 || list[0].Size != 7 {
		t.Errorf("List = %+v, %v", list, err)
	}
}

func TestInstruction(t *testing.T) {
	f := newAccountServer()
	f.start(t)
	c := NewCommands(f.session)
	ctx := context.Background()

	requested := time.Date(2026, 12, 24, 19, 0, 0, 0, time.UTC)

	for id, want := range map[string]domain.Instruction{
		"c1": {Account: "m1", Requested: requested},
		"c2": {}, "c3": {}, "c4": {},
		"c6": {Account: "m1", Refused: true}, "c7": {Account: "m1", Refused: true}, "c8": {Account: "m1", Refused: true},
		"c9": {Account: "m1"}, // the printer may have started it
	} {
		if got, err := c.Instruction(ctx, id); err != nil || got != want {
			t.Errorf("Instruction(%s) = %+v, %v; want %+v", id, got, err, want)
		}
	}

	if _, err := c.Instruction(ctx, "c5"); err == nil || !strings.Contains(err.Error(), "BROKEN") {
		t.Errorf("a server failure: %v", err)
	}
}
