package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/socketmode"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
	"github.com/denhac/prusa-connect-local-bot/internal/secret"
)

const team = "T0TEAM"

// echo answers every command with its text, so a test sees what reached it.
type echo struct{}

func (echo) Handle(ctx context.Context, r domain.Request, u domain.UI) {
	_ = u.Respond(ctx, domain.Message{Lines: []string{"handled " + r.Text}})
}

func (echo) Interact(ctx context.Context, it domain.Interaction, u domain.UI) {
	_ = u.Respond(ctx, domain.Message{Lines: []string{"clicked " + it.Action}})
}

// fakeSlack is the Web API calls the runner makes, and a response_url that
// keeps what it was sent.
type fakeSlack struct {
	mu       sync.Mutex
	users    map[string]map[string]any
	answers  []slack.WebhookMessage
	userHits int
}

func (f *fakeSlack) server(t *testing.T) *httptest.Server {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/users.info", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()

		f.mu.Lock()
		f.userHits++
		user, ok := f.users[r.Form.Get("user")]
		f.mu.Unlock()

		if !ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "user_not_found"})

			return
		}

		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": user})
	})
	mux.HandleFunc("/respond", func(w http.ResponseWriter, r *http.Request) {
		var msg slack.WebhookMessage

		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &msg); err != nil {
			t.Errorf("response_url got %s: %v", body, err)
		}

		f.mu.Lock()
		f.answers = append(f.answers, msg)
		f.mu.Unlock()
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	return server
}

func newRunner(t *testing.T, f *fakeSlack, allowGuests bool) (*Runner, *slack.Client, *httptest.Server) {
	t.Helper()

	server := f.server(t)
	r := New(Config{
		BotToken: secret.New("xoxb-test"), AppToken: secret.New("xapp-test"),
		AllowGuests: allowGuests, APIURL: server.URL + "/api/",
	}, echo{}, slog.New(slog.DiscardHandler), time.Now)
	r.team = team

	return r, r.api(), server
}

func command(server *httptest.Server, user, teamID, text string) slack.SlashCommand {
	return slack.SlashCommand{TeamID: teamID, UserID: user, Text: text, ResponseURL: server.URL + "/respond"}
}

func TestAnswer(t *testing.T) {
	f := &fakeSlack{users: map[string]map[string]any{
		"U1":     {"id": "U1"},
		"UGUEST": {"id": "UGUEST", "is_restricted": true},
		"UGONE":  {"id": "UGONE", "deleted": true},
	}}

	cases := map[string]struct {
		user, team string
		guests     bool
		want       string
	}{
		"a member":           {user: "U1", team: team, want: "handled bot"},
		"another workspace":  {user: "U1", team: "T0OTHER", want: "only in its own workspace"},
		"a guest":            {user: "UGUEST", team: team, want: "Guest accounts cannot"},
		"a guest, allowed":   {user: "UGUEST", team: team, guests: true, want: "handled bot"},
		"a deactivated user": {user: "UGONE", team: team, guests: true, want: "Guest accounts cannot"},
		"an unknown user":    {user: "UNOPE", team: team, want: "cannot check your Slack account"},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r, api, server := newRunner(t, f, c.guests)
			before := len(f.answers)

			r.start(context.Background(), api, command(server, c.user, c.team, "bot"))
			r.wg.Wait()

			if len(f.answers) != before+1 {
				t.Fatalf("response_url got %d answers", len(f.answers)-before)
			}

			if text := f.answers[len(f.answers)-1].Text; !strings.Contains(text, c.want) {
				t.Errorf("answered %q, want %q", text, c.want)
			}
		})
	}
}

func TestGuestAnswerIsCached(t *testing.T) {
	f := &fakeSlack{users: map[string]map[string]any{"U1": {"id": "U1"}}}
	r, api, _ := newRunner(t, f, false)

	for range 3 {
		r.answer(context.Background(), api, team, "U1", "help")
	}

	if f.userHits != 1 {
		t.Errorf("users.info was asked %d times, want 1", f.userHits)
	}
}

func TestRespondIsEphemeral(t *testing.T) {
	f := &fakeSlack{users: map[string]map[string]any{"U1": {"id": "U1"}}}
	r, api, server := newRunner(t, f, false)

	r.start(context.Background(), api, command(server, "U1", team, "help"))
	r.wg.Wait()

	if len(f.answers) != 1 {
		t.Fatalf("response_url got %d answers", len(f.answers))
	}

	if got := f.answers[0]; got.ResponseType != slack.ResponseTypeEphemeral || got.Text != "handled help" {
		t.Errorf("answered %+v", got)
	}
}

func TestClassify(t *testing.T) {
	if err := classify("auth.test", errors.New("invalid_auth")); !errors.Is(err, ErrAuth) {
		t.Errorf("invalid_auth is %v", err)
	}

	if err := classify("auth.test", slack.SlackErrorResponse{Err: "token_revoked"}); !errors.Is(err, ErrAuth) {
		t.Errorf("token_revoked is %v", err)
	}

	if err := classify("socket mode", errors.New("dial tcp: timeout")); errors.Is(err, ErrAuth) {
		t.Errorf("a network error is %v", err)
	}
}

// TestRunStopsOnARefusedToken runs the whole loop against a Slack that refuses
// the token: it must stop, say so, and not retry.
func TestRunStopsOnARefusedToken(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth.test", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_auth"})
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	r := New(Config{BotToken: secret.New("xoxb-x"), AppToken: secret.New("xapp-x"), APIURL: server.URL + "/api/"},
		echo{}, slog.New(slog.DiscardHandler), time.Now)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := r.Run(ctx); !errors.Is(err, ErrAuth) {
		t.Fatalf("Run returned %v", err)
	}

	if r.Status().State != domain.SlackAuth {
		t.Errorf("status is %+v", r.Status())
	}
}

func TestModalView(t *testing.T) {
	v := modalView(domain.Modal{
		Message:  domain.Message{Title: "A title that is far too long for Slack", Lines: []string{"Pick one."}},
		Inputs:   []domain.Input{{ID: "username", Label: "Username", Initial: "example.user-2"}},
		Callback: "signup-name", Submit: "Create", Meta: `{"code":"ABCD"}`,
	})

	if v.Title.Text != "A title that is far too " || v.Submit == nil || v.CallbackID != "signup-name" || v.PrivateMetadata != `{"code":"ABCD"}` {
		t.Errorf("view is %+v", v)
	}

	encoded, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(encoded), `"initial_value":"example.user-2"`) || !strings.Contains(string(encoded), `"block_id":"username"`) {
		t.Errorf("the input went out as %s", encoded)
	}

	cards, _ := json.Marshal(modalView(domain.Modal{Message: domain.Message{Cards: []domain.Card{{Icon: "🟢", Title: "XL", State: "Idle"}}}}))
	if !strings.Contains(string(cards), `"text":"XL","style":{"bold":true}`) {
		t.Errorf("a window's card went out as %s", cards)
	}

	if bare := modalView(domain.Modal{Message: domain.Message{Title: "Done", Lines: []string{"x"}}}); bare.Submit != nil {
		t.Error("a window with no callback has a submit button")
	}
}

// TestModalChoices draws up to 10 choices as checkboxes with their details,
// more as a menu that picks several, and an optional field as optional.
func TestModalChoices(t *testing.T) {
	few := []domain.Choice{{Value: "a", Label: "MK4S-1", Detail: "printing"}, {Value: "b", Label: "XL"}}

	encoded, err := json.Marshal(modalView(domain.Modal{Message: domain.Message{Title: "Printer status"}, Inputs: []domain.Input{
		{ID: "printers", Label: "Printers", Choices: few},
		{ID: "post", Label: "Share", Optional: true, Choices: []domain.Choice{{Value: "post", Label: "Post it", Ticked: true}}},
	}}))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{`"type":"checkboxes"`, `"action_id":"printers"`, `"value":"a"`, `"text":"printing"`, `"optional":true`} {
		if !strings.Contains(string(encoded), want) {
			t.Errorf("the window lacks %s: %s", want, encoded)
		}
	}

	// Only the box that starts ticked is sent as ticked.
	if out := string(encoded); strings.Count(out, `"initial_options"`) != 1 ||
		!strings.Contains(out, `"initial_options":[{"text":{"type":"plain_text","text":"Post it","emoji":false},"value":"post"}]`) {
		t.Errorf("the ticked box went out as %s", out)
	}

	var many []domain.Choice
	for i := range 12 {
		many = append(many, domain.Choice{Value: fmt.Sprint(i), Label: fmt.Sprint("printer ", i), Detail: "idle", Ticked: i == 3})
	}

	encoded, _ = json.Marshal(modalView(domain.Modal{Inputs: []domain.Input{{ID: "printers", Label: "Printers", Choices: many}}}))
	if !strings.Contains(string(encoded), `"type":"multi_static_select"`) || strings.Contains(string(encoded), `"description"`) ||
		!strings.Contains(string(encoded), `"initial_options":[{"text":{"type":"plain_text","text":"printer 3"`) {
		t.Errorf("12 choices went out as %s", encoded)
	}
}

func TestRenderButtonsAndLink(t *testing.T) {
	encoded, err := json.Marshal(Render(domain.Message{
		Lines:   []string{"Suspend example.user?"},
		Link:    "https://printserver.example/link?for=A&B",
		Buttons: []domain.Button{{Action: "suspend-confirm", Value: "tok", Label: "Suspend", Danger: true}},
	}))
	if err != nil {
		t.Fatal(err)
	}

	out := string(encoded)
	for _, want := range []string{`"action_id":"suspend-confirm"`, `"value":"tok"`, `"style":"danger"`, "\\u003chttps://printserver.example/link?for=A\\u0026amp;B\\u003e"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
}

// TestModalPicksOne draws a pick of one as radio buttons, past 10 as a menu,
// a person as a user picker, and a message's parts in a window.
func TestModalPicksOne(t *testing.T) {
	few := []domain.Choice{{Value: "status", Label: "status", Detail: "Choose printers."}, {Value: "bot", Label: "bot"}}

	encoded, err := json.Marshal(modalView(domain.Modal{
		Message: domain.Message{
			Title: "Printer bot", Footer: "Or type it.",
			Groups:  []domain.Group{{Heading: "Admins", Items: []domain.Item{{Code: "/prusaconnect lookup", Text: "Look up."}}}},
			Buttons: []domain.Button{{Action: "suspend-confirm", Value: "tok", Label: "Suspend"}},
		},
		Callback: "menu", Submit: "Next",
		Inputs: []domain.Input{
			{ID: "command", Label: "Command", Choices: few, One: true},
			{ID: "who", Label: "Who", Person: true, Optional: true},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		`"type":"radio_buttons"`, `"action_id":"command"`, `"text":"Choose printers."`,
		`"type":"users_select"`, `"action_id":"who"`, `"text":"Or type it."`, `*Admins*`, `"action_id":"suspend-confirm"`,
		`"submit":{"type":"plain_text","text":"Next"`,
	} {
		if !strings.Contains(string(encoded), want) {
			t.Errorf("the window lacks %s: %s", want, encoded)
		}
	}

	var many []domain.Choice
	for i := range 12 {
		many = append(many, domain.Choice{Value: fmt.Sprint(i), Label: fmt.Sprint("command ", i)})
	}

	encoded, _ = json.Marshal(modalView(domain.Modal{Inputs: []domain.Input{{ID: "command", Label: "Command", Choices: many, One: true}}}))
	if !strings.Contains(string(encoded), `"type":"static_select"`) {
		t.Errorf("12 choices of one went out as %s", encoded)
	}

	if v := modalView(domain.Modal{Message: domain.Message{Title: "Done"}, Callback: "menu-answer"}); v.Submit != nil {
		t.Errorf("a window with no submit label has a submit: %+v", v.Submit)
	}
}

// TestInteractionOf reads each kind of field of a submit, and a click in a
// window with the window's id.
func TestInteractionOf(t *testing.T) {
	var cb slack.InteractionCallback
	cb.Type, cb.User.ID = slack.InteractionTypeViewSubmission, "U1"
	cb.View.ID, cb.View.CallbackID, cb.View.PrivateMetadata = "V1", "menu-run", "C0BOTS\nlookup"
	cb.View.State = &slack.ViewState{Values: map[string]map[string]slack.BlockAction{
		"command":   {"command": {Type: slack.ActionType(slack.METRadioButtons), SelectedOption: slack.OptionBlockObject{Value: "lookup"}}},
		"who":       {"who": {Type: slack.ActionType(slack.OptTypeUser), SelectedUser: "U0EXAMPLE"}},
		"who-typed": {"who-typed": {Type: "plain_text_input", Value: "abcd"}},
		"printers":  {"printers": {Type: slack.ActionType(slack.METCheckboxGroups), SelectedOptions: []slack.OptionBlockObject{{Value: "a"}, {Value: "b"}}}},
		"empty":     {"empty": {Type: slack.ActionType(slack.METRadioButtons)}},
	}}

	it, ok := interactionOf(cb)
	switch {
	case !ok, it.ModalID != "V1", it.Callback != "menu-run", it.Meta != "C0BOTS\nlookup":
		t.Errorf("the submit read as %+v", it)
	case fmt.Sprint(it.Picked["command"], it.Picked["who"], it.Picked["printers"]) != "[lookup] [U0EXAMPLE] [a b]":
		t.Errorf("picked %v", it.Picked)
	case it.Inputs["who-typed"] != "abcd", len(it.Picked["empty"]) != 0:
		t.Errorf("inputs %v, picked %v", it.Inputs, it.Picked)
	}

	var click slack.InteractionCallback
	click.Type, click.View.ID = slack.InteractionTypeBlockActions, "V2"
	click.ActionCallback.BlockActions = []*slack.BlockAction{{ActionID: "suspend-confirm", Value: "tok"}}

	if it, ok := interactionOf(click); !ok || it.Action != "suspend-confirm" || it.ModalID != "V2" || it.Callback != "" {
		t.Errorf("the click read as %+v", it)
	}

	click.ActionCallback.BlockActions = nil
	if _, ok := interactionOf(click); ok {
		t.Error("a click with no action was read")
	}
}

// acks keeps the payload of each acknowledgement, nil for an empty one.
type acks struct{ payloads []any }

func (a *acks) Ack(_ socketmode.Request, payload ...any) error {
	a.payloads = append(a.payloads, append(payload, nil)[0])

	return nil
}

// clicks counts what reaches the bot.
type clicks struct {
	echo

	mu   sync.Mutex
	seen []domain.Interaction
}

func (c *clicks) Interact(_ context.Context, it domain.Interaction, _ domain.UI) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.seen = append(c.seen, it)
}

// TestClosingSubmit presses Done on a window that shows a password. The
// acknowledgement is empty, which closes the window, and the password that
// Slack sends along reaches neither the bot nor the log. Another window's
// submit still reaches the bot.
func TestClosingSubmit(t *testing.T) {
	const password = "maple-river-lantern"

	f := &fakeSlack{users: map[string]map[string]any{"U1": {"id": "U1"}}}
	r, api, _ := newRunner(t, f, false)

	var log bytes.Buffer

	bot := &clicks{}
	r.handler, r.log = bot, slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))

	submit := func(callback string) *acks {
		var cb slack.InteractionCallback
		cb.Type, cb.User.ID, cb.Team.ID = slack.InteractionTypeViewSubmission, "U1", team
		cb.View.ID, cb.View.CallbackID = "V1", callback
		cb.View.State = &slack.ViewState{Values: map[string]map[string]slack.BlockAction{
			"shown-password": {"shown-password": {Type: "plain_text_input", Value: password}},
		}}

		got := &acks{}
		r.dispatch(context.Background(), got, api, socketmode.Event{
			Type: socketmode.EventTypeInteractive, Data: cb, Request: &socketmode.Request{EnvelopeID: "E1"},
		})
		r.wg.Wait()

		return got
	}

	if got := submit(domain.CallbackClose); len(got.payloads) != 1 || got.payloads[0] != nil {
		t.Errorf("Done was acknowledged with %+v", got.payloads)
	}

	if len(bot.seen) != 0 || strings.Contains(log.String(), password) {
		t.Errorf("Done reached the bot %d times and logged %q", len(bot.seen), log.String())
	}

	if got := submit("signup-name"); len(got.payloads) != 1 || got.payloads[0] == nil || len(bot.seen) != 1 {
		t.Errorf("another submit was acknowledged with %+v and reached the bot %d times", got.payloads, len(bot.seen))
	}
}

// held is a bot whose answer to a window's submit waits for release.
type held struct {
	echo
	release chan struct{}
}

func (h held) Interact(context.Context, domain.Interaction, domain.UI) { <-h.release }

// ackOrder is the envelopes acknowledged, in order.
type ackOrder chan string

func (o ackOrder) Ack(req socketmode.Request, _ ...any) error {
	o <- req.EnvelopeID

	return nil
}

// TestASlowSubmitHoldsUpNobody acknowledges a command while a window's submit
// still waits for its answer. Slack gives each 3 seconds.
func TestASlowSubmitHoldsUpNobody(t *testing.T) {
	f := &fakeSlack{users: map[string]map[string]any{"U1": {"id": "U1"}}}
	r, api, server := newRunner(t, f, false)

	bot := held{release: make(chan struct{})}
	r.handler = bot

	var cb slack.InteractionCallback
	cb.Type, cb.User.ID, cb.Team.ID = slack.InteractionTypeViewSubmission, "U1", team
	cb.View.ID, cb.View.CallbackID = "V1", "lock-pick"

	acked := make(ackOrder, 2)
	r.dispatch(context.Background(), acked, api, socketmode.Event{
		Type: socketmode.EventTypeInteractive, Data: cb, Request: &socketmode.Request{EnvelopeID: "submit"},
	})
	r.dispatch(context.Background(), acked, api, socketmode.Event{
		Type: socketmode.EventTypeSlashCommand, Data: command(server, "U1", team, "bot"), Request: &socketmode.Request{EnvelopeID: "command"},
	})

	if first := <-acked; first != "command" {
		t.Errorf("the %s was acknowledged first", first)
	}

	close(bot.release)
	r.wg.Wait()

	if second := <-acked; second != "submit" {
		t.Errorf("then the %s was acknowledged", second)
	}
}
