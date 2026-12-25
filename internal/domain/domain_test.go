package domain

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

var start = time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)

// fakeFleet answers from fixed printers and prints.
type fakeFleet struct {
	printers []Printer
	current  map[string]*Job
	history  map[string][]Job
	err      error
}

func (f fakeFleet) Printers(context.Context) ([]Printer, error) { return f.printers, f.err }

func (f fakeFleet) Jobs(_ context.Context, device string) (*Job, *Job, error) {
	return f.current[device], nil, f.err
}

func (f fakeFleet) History(_ context.Context, device string, _ time.Time, limit int) ([]Job, error) {
	h := f.history[device]

	return h[:min(len(h), limit)], f.err
}

// fakeChat keeps what was posted.
type fakeChat struct {
	posts   []Message
	uploads []string
	err     error
}

func (c *fakeChat) Post(_ context.Context, _ string, m Message) (string, error) {
	c.posts = append(c.posts, m)

	return "ts", c.err
}

func (c *fakeChat) Reply(_ context.Context, _, _ string, m Message) (string, error) {
	c.posts = append(c.posts, m)

	return "ts", c.err
}

func (c *fakeChat) Update(context.Context, string, string, Message) error { return c.err }

func (c *fakeChat) Upload(_ context.Context, _, _ string, _ []byte, title string) error {
	c.uploads = append(c.uploads, title)

	return c.err
}

// fakeStills has a camera for the printers listed.
type fakeStills struct {
	cameras map[string]error
}

func (s fakeStills) Has(device string) bool { _, ok := s.cameras[device]; return ok }

func (s fakeStills) Still(_ context.Context, device string, _ bool) ([]byte, error) {
	err, ok := s.cameras[device]
	if !ok {
		return nil, ErrNoCamera
	}

	return []byte{0xff, 0xd8}, err
}

const bots = "C0BOTS"

// fakeUI keeps what a command said, opened and sent.
type fakeUI struct {
	said      []Message
	modals    []Modal
	dms       []Message
	updateErr error
	openErr   error
}

func (u *fakeUI) Respond(_ context.Context, m Message) error { u.said = append(u.said, m); return nil }

func (u *fakeUI) OpenModal(_ context.Context, m Modal) (string, error) {
	if u.openErr != nil {
		return "", u.openErr
	}

	u.modals = append(u.modals, m)

	return "V1", nil
}

func (u *fakeUI) UpdateModal(_ context.Context, _ string, m Modal) error {
	if u.updateErr != nil {
		return u.updateErr
	}

	u.modals = append(u.modals, m)

	return nil
}

func (u *fakeUI) DM(_ context.Context, m Message) error { u.dms = append(u.dms, m); return nil }

func (u *fakeUI) last() Modal {
	if len(u.modals) == 0 {
		return Modal{}
	}

	return u.modals[len(u.modals)-1]
}

// askWith runs a command through a given UI and answers what it said last.
func askWith(b *Bot, r Request, ui *fakeUI) Message {
	b.Handle(context.Background(), r, ui)

	if len(ui.said) == 0 {
		return Message{}
	}

	return ui.said[len(ui.said)-1]
}

// ask runs a command and answers what it said last.
func ask(b *Bot, r Request) Message {
	ui := &fakeUI{}
	b.Handle(context.Background(), r, ui)

	if len(ui.said) == 0 {
		return Message{}
	}

	return ui.said[len(ui.said)-1]
}

func newBot(fleet Fleet, chat Chat, stills Stills) *Bot {
	return NewBot(BotConfig{
		Fleet: fleet, Chat: chat, Stills: stills, StatusChannel: bots,
		Health: func() Health {
			return Health{
				Version: "0.2.0", SDKVersion: "v0.1.0-beta.2", Started: start,
				Slack:  SlackStatus{State: SlackConnected, Since: start},
				Notify: NotifyStatus{Running: true},
			}
		},
		Now: func() time.Time { return start.Add(90 * time.Minute) },
	})
}

func text(m Message) string {
	parts := append([]string{m.Title}, m.Lines...)
	for _, f := range m.Fields {
		parts = append(parts, f.Label+": "+f.Value)
	}

	for _, c := range m.Cards {
		parts = append(parts, c.Icon+" "+c.Title+" · "+c.State)
		parts = append(parts, c.Lines...)
	}

	return strings.Join(parts, "\n")
}

// TestEveryCommandHasAHandler holds the command table and the handlers to
// each other, so help never lists a command that does nothing.
func TestEveryCommandHasAHandler(t *testing.T) {
	handlers := newBot(fakeFleet{}, nil, nil).handlers()

	for _, c := range Commands() {
		if _, ok := handlers[c.Name]; !ok {
			t.Errorf("command %q has no handler", c.Name)
		}

		if c.Summary == "" {
			t.Errorf("command %q has no summary", c.Name)
		}
	}

	for name := range handlers {
		if _, ok := Lookup(name); !ok {
			t.Errorf("handler %q is not in Commands", name)
		}
	}
}

func TestParse(t *testing.T) {
	cases := map[string]struct {
		name string
		args []string
	}{
		"":                   {"help", nil},
		"   ":                {"help", nil},
		"BOT":                {"bot", []string{}},
		"status  MK4S-1 now": {"status", []string{"MK4S-1", "now"}},
	}

	for in, want := range cases {
		name, args := Parse(in)
		if name != want.name || !slices.Equal(args, want.args) {
			t.Errorf("Parse(%q) = %q %q, want %q %q", in, name, args, want.name, want.args)
		}
	}
}

func helpText(m Message) string {
	var b strings.Builder

	for _, g := range m.Groups {
		b.WriteString(g.Heading + "\n")

		for _, it := range g.Items {
			b.WriteString(it.Code + " " + it.Text + "\n")
		}
	}

	return b.String()
}

// TestHelpListsEveryCommand lists every command for an admin, and the admin
// commands for nobody else.
func TestHelpListsEveryCommand(t *testing.T) {
	forAdmin, forMember := helpText(Help(true)), helpText(Help(false))

	for _, c := range Commands() {
		word := SlashCommand + " " + c.Name + " " // helpText puts a space after every usage
		if !strings.Contains(forAdmin, word) {
			t.Errorf("an admin's help does not list %s", c.Name)
		}

		listed := strings.Contains(forMember, word)
		if listed != (c.Who != Admins) {
			t.Errorf("a member's help lists %s: %v", c.Name, listed)
		}
	}

	if strings.Contains(forMember, groupAdmins) {
		t.Error("a member's help has the admin heading")
	}
}

func TestUnknownCommand(t *testing.T) {
	got := ask(newBot(fakeFleet{}, nil, nil), Request{Text: "frobnicate"})
	if !strings.Contains(text(got), `"frobnicate"`) {
		t.Errorf("answer %+v", got)
	}
}

func TestBotStatus(t *testing.T) {
	fleet := fakeFleet{printers: []Printer{{ID: "a", Connected: true}, {ID: "b"}}}
	got := ask(newBot(fleet, nil, nil), Request{Text: "bot"})

	want := map[string]string{
		"Version":         "0.2.0 (SDK v0.1.0-beta.2)",
		"Running for":     "1 h 30 min",
		"Slack":           "connected for 1 h 30 min",
		"Status messages": "on",
		"Printers":        "2 visible, 1 online",
	}
	for _, f := range got.Fields {
		if w, ok := want[f.Label]; ok && f.Value != w {
			t.Errorf("%s is %q, want %q", f.Label, f.Value, w)
		}

		delete(want, f.Label)
	}

	if len(want) > 0 {
		t.Errorf("fields missing: %v", want)
	}
}

func TestBotStatusWithoutTheFleet(t *testing.T) {
	got := ask(newBot(fakeFleet{err: errors.New("not ready")}, nil, nil), Request{Text: "bot"})
	if !strings.Contains(text(got), "cannot read the printers right now") {
		t.Errorf("answered %s", text(got))
	}
}

// TestMemberCommandsOnlyInBots keeps printer status in the members' channel
// until phase 2 checks membership itself.
func TestMemberCommandsOnlyInBots(t *testing.T) {
	bot := newBot(fakeFleet{printers: []Printer{{ID: "a", Name: "MK4S-1", Connected: true}}}, &fakeChat{}, nil)

	for _, cmd := range []string{"status", "jobs", "snap"} {
		got := ask(bot, Request{Channel: "C0PUBLIC", Text: cmd})
		if !strings.Contains(text(got), "in #bots") {
			t.Errorf("%s outside #bots answered %s", cmd, text(got))
		}
	}

	if got := ask(bot, Request{Channel: "C0PUBLIC", Text: "help"}); strings.Contains(text(got), "Use ") {
		t.Errorf("help was refused outside #bots: %s", text(got))
	}
}

func TestStatus(t *testing.T) {
	fleet := fakeFleet{
		printers: []Printer{
			{ID: "b", Name: "XL", Connected: true, State: "IDLE", Nozzle: Temp{Now: 25, Known: true}, Bed: Temp{Now: 24, Known: true}},
			{ID: "a", Name: "MK4S-1", Connected: true, State: "PRINTING",
				Nozzle: Temp{Now: 215, Target: 215, Known: true}, Bed: Temp{Now: 60, Target: 60, Known: true}},
			{ID: "c", Name: "Mini", Connected: false},
		},
		current: map[string]*Job{"a": {ID: "j1", File: "bracket.bgcode", Progress: 45, TimeRemaining: 70 * time.Minute}},
	}

	// With no window to open, status alone answers for every printer.
	ui := &fakeUI{openErr: errors.New("no trigger")}
	newBot(fleet, nil, nil).Handle(context.Background(), Request{Channel: bots, Text: "status"}, ui)
	got := ui.said[len(ui.said)-1]
	want := "Printers\n" +
		"⚪ Mini · Offline\n" +
		"🔵 MK4S-1 · Printing\n" +
		"bracket\n" +
		"█████░░░░░ 45% · 1 h 10 min left\n" +
		"Nozzle 215 °C · Bed 60 °C\n" +
		"🟢 XL · Idle"

	if text(got) != want {
		t.Errorf("status answered\n%s\nwant\n%s", text(got), want)
	}

	one := ask(newBot(fleet, nil, nil), Request{Channel: bots, Text: "status mk4"})
	if len(one.Cards) != 1 || one.Cards[0].Title != "MK4S-1" {
		t.Errorf("status mk4 answered %s", text(one))
	}

	none := ask(newBot(fleet, nil, nil), Request{Channel: bots, Text: "status nope"})
	if !strings.Contains(text(none), "The printers are: Mini, MK4S-1, XL") {
		t.Errorf("status nope answered %s", text(none))
	}
}

// TestStatusPicker opens a window with a box for each printer, and answers
// the ticked ones in the window, or posted in #bots.
func TestStatusPicker(t *testing.T) {
	fleet := fakeFleet{printers: []Printer{
		{ID: "a", Name: "MK4S-1", Connected: true, State: "PRINTING"},
		{ID: "b", Name: "XL", Connected: true, State: "IDLE"},
		{ID: "c", Name: "Mini"},
	}}
	chat := &fakeChat{}
	bot := newBot(fleet, chat, nil)

	ui := &fakeUI{}
	bot.Handle(context.Background(), Request{Channel: bots, Text: "status"}, ui)

	picker := ui.last()
	if len(ui.said) != 0 || picker.Callback != statusPick || picker.Meta != bots || len(picker.Inputs) != 2 {
		t.Fatalf("status opened %+v and said %+v", picker, ui.said)
	}

	choices := picker.Inputs[0].Choices
	if len(choices) != 3 || choices[1] != (Choice{Value: "a", Label: "MK4S-1", Detail: "printing"}) || choices[0].Detail != "offline" ||
		!picker.Inputs[1].Optional {
		t.Errorf("the choices are %+v", picker.Inputs)
	}

	submit := func(picked map[string][]string, meta string) *fakeUI {
		ui := &fakeUI{}
		bot.Interact(context.Background(), Interaction{Callback: statusPick, ModalID: "V1", Meta: meta, Picked: picked}, ui)

		return ui
	}

	shown := submit(map[string][]string{"printers": {"b", "c"}}, bots).last()
	if len(shown.Cards) != 2 || shown.Cards[0].State != "Offline" || shown.Cards[1].Title != "XL" || len(chat.posts) != 0 {
		t.Errorf("the window shows %+v", shown)
	}

	posted := submit(map[string][]string{"printers": {"a"}, "post": {"post"}}, bots).last()
	if !strings.Contains(strings.Join(posted.Lines, " "), "Posted in #bots") || len(chat.posts) != 1 || len(chat.posts[0].Cards) != 1 {
		t.Errorf("posting showed %+v and posted %+v", posted, chat.posts)
	}

	elsewhere := submit(map[string][]string{"printers": {"a"}, "post": {"post"}}, "C0OTHER").last()
	if !strings.Contains(strings.Join(elsewhere.Lines, " "), "only in #bots") || len(chat.posts) != 1 {
		t.Errorf("a window from another channel posted: %+v", elsewhere)
	}

	gone := submit(map[string][]string{"printers": {"zz"}}, bots).last()
	if !strings.Contains(strings.Join(gone.Lines, " "), "gone") {
		t.Errorf("a printer that went away: %+v", gone)
	}
}

// TestStatusCards draws each state, and says of the heaters only what
// somebody would want to know.
func TestStatusCards(t *testing.T) {
	cold := Temp{Now: 24, Known: true}

	cases := map[string]struct {
		p    Printer
		want string
	}{
		"cold heaters":      {Printer{Connected: true, State: "IDLE", Nozzle: cold, Bed: cold}, "🟢 P · Idle"},
		"no reading":        {Printer{Connected: true, State: "READY"}, "🟢 P · Ready"},
		"heating":           {Printer{Connected: true, State: "BUSY", Nozzle: Temp{Now: 180, Target: 215, Known: true}, Bed: cold}, "🔵 P · Busy\nNozzle 180 → 215 °C"},
		"at temperature":    {Printer{Connected: true, State: "PAUSED", Nozzle: Temp{Now: 213.4, Target: 215, Known: true}, Bed: cold}, "🟡 P · Paused\nNozzle 213 °C"},
		"off and still hot": {Printer{Connected: true, State: "FINISHED", Nozzle: Temp{Now: 120, Known: true}, Bed: Temp{Now: 55, Known: true}}, "🟡 P · Finished\nNozzle 120 °C · Bed 55 °C"},
		"a question":        {Printer{Connected: true, State: "ATTENTION", Dialog: &Dialog{Title: "Filament runout"}}, "🟡 P · Needs attention\nAsking: Filament runout"},
		"an error":          {Printer{Connected: true, State: "ERROR"}, "🔴 P · Error"},
		"no state":          {Printer{Connected: true}, "⚪ P · Online"},
		"an unknown state":  {Printer{Connected: true, State: "MANIPULATING"}, "⚪ P · Manipulating"},
		"offline":           {Printer{State: "PRINTING", Nozzle: Temp{Now: 215, Target: 215, Known: true}}, "⚪ P · Offline"},
	}

	for name, c := range cases {
		c.p.Name = "P"

		if got := text(Message{Cards: newBot(fakeFleet{}, nil, nil).statusOf(context.Background(), []Printer{c.p}).Cards}); got != "\n"+c.want {
			t.Errorf("%s: drew %q, want %q", name, got, c.want)
		}
	}

	for percent, want := range map[float64]string{-1: "░░░░░░░░░░", 4: "░░░░░░░░░░", 45: "█████░░░░░", 100: "██████████", 130: "██████████"} {
		if got := bar(percent); got != want {
			t.Errorf("%v%% drew %s, want %s", percent, got, want)
		}
	}
}

// TestStatusNamesWhosePrintItIs says what the start post says, with a name in
// place of the mention.
func TestStatusNamesWhosePrintItIs(t *testing.T) {
	bot := newBot(fakeFleet{
		printers: []Printer{{ID: "a", Name: "XL", Connected: true, State: "PRINTING"}},
		current:  map[string]*Job{"a": {ID: "j1", File: "bracket.bgcode", Progress: 50}},
	}, nil, nil)
	bot.cfg.Directory = names{"U1": "Example Person"}

	for name, c := range map[string]struct {
		by   Byline
		none bool
		want string
	}{
		"a chat user":           {by: Byline{Text: "Started by", Who: Person{Chat: "U1", Name: "example.user"}}, want: "\nStarted by Example Person"},
		"one Slack cannot name": {by: Byline{Text: "Uploaded by", Who: Person{Chat: "U9", Name: "other.user"}}, want: "\nUploaded by other.user"},
		"an account alone":      {by: Byline{Text: "Started by", Who: Person{Name: "admin"}}, want: "\nStarted by admin"},
		"no name at all":        {by: Byline{Text: "Started by", Who: Person{Chat: "U9"}}},
		"nobody":                {none: true},
	} {
		bot.cfg.Byline = func(job string) (Byline, bool) { return c.by, job == "j1" && !c.none }

		got := text(ask(bot, Request{Channel: bots, Text: "status XL"}))
		if want := "Printers\n🔵 XL · Printing\nbracket\n█████░░░░░ 50%" + c.want; got != want {
			t.Errorf("%s: status answered\n%s\nwant\n%s", name, got, want)
		}

		if strings.Contains(got, "U1") || strings.Contains(got, "U9") {
			t.Errorf("%s: status shows a Slack id: %s", name, got)
		}
	}
}

func TestGlanceName(t *testing.T) {
	for file, want := range map[string]string{
		"enclosure-remix-by-someone(1)_1_0.4n_0.25mm_PETG,PETG_XLIS_14h50m.bgcode": "enclosure-remix-by-someone(1)_1",
		"bracket_0.4n_0.2mm_PLA_MK4S_1d2h5m.GCODE":                                 "bracket",
		"bracket_v2.bgcode":     "bracket_v2",
		"vase_0.6n_draft.gcode": "vase_0.6n_draft",
		".bgcode":               ".bgcode",
		"a print":               "a print",
		strings.Repeat("a", 60): strings.Repeat("a", 60),
		strings.Repeat("a", 50) + strings.Repeat("é", 20) + "_1.bgcode": strings.Repeat("a", 44) + "…" + strings.Repeat("é", 13) + "_1",
	} {
		if got := glanceName(file); got != want {
			t.Errorf("%s is shown as %s, want %s", file, got, want)
		}
	}
}

func TestStatusHere(t *testing.T) {
	chat := &fakeChat{}
	fleet := fakeFleet{printers: []Printer{{ID: "a", Name: "MK4S-1", Connected: true, State: "IDLE"}}}

	got := ask(newBot(fleet, chat, nil), Request{Channel: bots, Text: "status --here"})
	if text(got) != "\nPosted." || len(chat.posts) != 1 || chat.posts[0].Title != "Printers" {
		t.Errorf("answered %q and posted %+v", text(got), chat.posts)
	}
}

func TestJobs(t *testing.T) {
	fleet := fakeFleet{
		printers: []Printer{{ID: "a", Name: "MK4S-1"}, {ID: "b", Name: "XL"}},
		history: map[string][]Job{
			"a": {{ID: "1", File: "old.bgcode", Outcome: OutcomeFinished, Started: start.Add(-3 * time.Hour), Ended: start.Add(-2 * time.Hour)}},
			"b": {{ID: "2", File: "new.bgcode", Outcome: OutcomeFailed, Started: start.Add(-time.Hour), Ended: start.Add(-30 * time.Minute)}},
		},
	}

	// With no window to open, jobs alone answers for every printer.
	got := askWith(newBot(fleet, nil, nil), Request{Channel: bots, Text: "jobs"}, &fakeUI{openErr: errors.New("no trigger")})
	if len(got.Lines) != 2 || !strings.HasPrefix(got.Lines[0], "❌ XL · new.bgcode · 30 min") ||
		!strings.HasPrefix(got.Lines[1], "✅ MK4S-1 · old.bgcode · 1 h 00 min") {
		t.Errorf("jobs answered %s", text(got))
	}
}

// TestJobsPicker opens a window of every printer, even one alone, and shows
// the ticked printers' last prints in it.
func TestJobsPicker(t *testing.T) {
	fleet := fakeFleet{
		printers: []Printer{{ID: "a", Name: "MK4S-1"}, {ID: "b", Name: "XL"}},
		history: map[string][]Job{
			"a": {{ID: "1", File: "old.bgcode", Outcome: OutcomeFinished, Started: start.Add(-3 * time.Hour), Ended: start.Add(-2 * time.Hour)}},
			"b": {{ID: "2", File: "new.bgcode", Outcome: OutcomeFailed, Started: start.Add(-time.Hour), Ended: start.Add(-30 * time.Minute)}},
		},
	}
	bot := newBot(fleet, nil, nil)

	ui := &fakeUI{}
	bot.Handle(context.Background(), Request{Channel: bots, Text: "jobs"}, ui)

	if picker := ui.last(); picker.Callback != jobsPick || len(picker.Inputs) != 1 || len(picker.Inputs[0].Choices) != 2 || len(ui.said) != 0 {
		t.Fatalf("jobs opened %+v and said %+v", picker, ui.said)
	}

	done := &fakeUI{}
	bot.Interact(context.Background(), Interaction{Callback: jobsPick, ModalID: "V1", Meta: bots, Picked: map[string][]string{"printers": {"a"}}}, done)

	if lines := done.last().Lines; len(lines) != 1 || !strings.HasPrefix(lines[0], "✅ MK4S-1 · old.bgcode") {
		t.Errorf("the window shows %q", lines)
	}

	one := &fakeUI{}
	newBot(fakeFleet{printers: []Printer{{ID: "a", Name: "MK4S-1"}}}, nil, nil).Handle(context.Background(), Request{Channel: bots, Text: "jobs"}, one)

	if one.last().Callback != jobsPick {
		t.Errorf("jobs with one printer did not open the window: %+v", one.said)
	}
}

func TestSnap(t *testing.T) {
	fleet := fakeFleet{printers: []Printer{{ID: "a", Name: "MK4S-1"}, {ID: "b", Name: "XL"}, {ID: "c", Name: "Mini"}}}
	stills := fakeStills{cameras: map[string]error{"a": nil, "b": ErrCameraBusy}}

	cases := map[string]string{
		"snap mk4s": "Posted.",
		"snap xl":   "XL's camera has no recent picture",
		"snap mini": "Mini has no camera set up.",
	}

	for in, want := range cases {
		chat := &fakeChat{}

		got := ask(newBot(fleet, chat, stills), Request{Channel: bots, Text: in})
		if !strings.Contains(text(got), want) {
			t.Errorf("%s answered %q, want %q", in, text(got), want)
		}

		if want == "Posted." && (len(chat.uploads) != 1 || !strings.HasPrefix(chat.uploads[0], "MK4S-1 at ")) {
			t.Errorf("%s uploaded %v", in, chat.uploads)
		}
	}
}

// TestSnapNotInChannel says to invite the bot when Slack will not take the
// picture because the bot is not in the channel.
func TestSnapNotInChannel(t *testing.T) {
	fleet := fakeFleet{printers: []Printer{{ID: "a", Name: "MK4S-1"}}}
	stills := fakeStills{cameras: map[string]error{"a": nil}}
	chat := &fakeChat{err: fmt.Errorf("file upload: %w: not_in_channel", ErrNotInChannel)}

	got := ask(newBot(fleet, chat, stills), Request{Channel: bots, Text: "snap mk4s-1"})
	if !strings.Contains(text(got), "Invite it with /invite") {
		t.Errorf("snap answered %q", text(got))
	}
}

// TestSnapPicker opens a window of the printers with a camera, posts a
// picture from each ticked one in #bots, and says how each went.
func TestSnapPicker(t *testing.T) {
	fleet := fakeFleet{printers: []Printer{{ID: "a", Name: "MK4S-1", Connected: true, State: "IDLE"}, {ID: "b", Name: "XL"}, {ID: "c", Name: "Mini"}}}
	stills := fakeStills{cameras: map[string]error{"a": nil, "b": ErrCameraBusy}}
	chat := &fakeChat{}
	bot := newBot(fleet, chat, stills)

	ui := &fakeUI{}
	bot.Handle(context.Background(), Request{Channel: bots, Text: "camera"}, ui)

	picker := ui.last()
	if picker.Callback != snapPick || picker.Meta != bots || len(picker.Inputs) != 1 || len(picker.Inputs[0].Choices) != 2 ||
		picker.Inputs[0].Choices[0] != (Choice{Value: "a", Label: "MK4S-1", Detail: "idle"}) {
		t.Fatalf("snap opened %+v", picker)
	}

	done := &fakeUI{}
	bot.Interact(context.Background(), Interaction{Callback: snapPick, ModalID: "V1", Meta: bots, Picked: map[string][]string{"printers": {"a", "b"}}}, done)

	lines := strings.Join(done.last().Lines, "\n")
	if len(chat.uploads) != 1 || !strings.Contains(lines, "MK4S-1: posted in #bots.") || !strings.Contains(lines, "XL's camera has no recent picture") {
		t.Errorf("posted %v and said %q", chat.uploads, lines)
	}

	other := &fakeUI{}
	bot.Interact(context.Background(), Interaction{Callback: snapPick, ModalID: "V1", Meta: "C0OTHER", Picked: map[string][]string{"printers": {"a"}}}, other)

	if len(chat.uploads) != 1 || !strings.Contains(strings.Join(other.last().Lines, " "), "only in #bots") {
		t.Errorf("a window from another channel posted: %+v", other.last())
	}

	// With no window to open, it asks which printer, as before.
	noWindow := &fakeUI{openErr: errors.New("no trigger")}
	bot.Handle(context.Background(), Request{Channel: bots, Text: "snap"}, noWindow)

	if got := text(noWindow.said[len(noWindow.said)-1]); !strings.Contains(got, "Which printer? These have a camera: MK4S-1, XL.") {
		t.Errorf("snap with no window said %q", got)
	}

	// With one camera, it opens the window too, and posts nothing yet.
	one, oneUI := &fakeChat{}, &fakeUI{}
	oneBot := newBot(fleet, one, fakeStills{cameras: map[string]error{"a": nil}})
	oneBot.Handle(context.Background(), Request{Channel: bots, Text: "snap"}, oneUI)

	if len(one.uploads) != 0 || oneUI.last().Callback != snapPick || len(oneUI.last().Inputs[0].Choices) != 1 {
		t.Errorf("snap with one camera posted %v and opened %+v", one.uploads, oneUI.last())
	}

	// With one camera and no window to open, it posts that one.
	oneBot.Handle(context.Background(), Request{Channel: bots, Text: "snap"}, &fakeUI{openErr: errors.New("no trigger")})

	if len(one.uploads) != 1 {
		t.Errorf("snap with one camera and no window posted %v", one.uploads)
	}
}

// TestAliases sends snapshot, cam and camera to snap, lists them on snap's
// help line, and gives none of them a line of its own.
func TestAliases(t *testing.T) {
	for _, word := range []string{"snapshot", "cam", "camera", "SNAPSHOT"} {
		name, _ := Parse(word)
		if c, ok := Lookup(name); !ok || c.Name != "snap" {
			t.Errorf("%s finds %+v", word, c)
		}
	}

	help := helpText(Help(true))
	if !strings.Contains(help, "Also: snapshot, cam, camera.") || strings.Contains(help, SlashCommand+" cam ") {
		t.Errorf("help is\n%s", help)
	}

	words := map[string]bool{}

	for _, c := range Commands() {
		for _, w := range append([]string{c.Name}, c.Aliases...) {
			if words[w] {
				t.Errorf("%q names two commands", w)
			}

			words[w] = true
		}
	}
}

func TestSpan(t *testing.T) {
	cases := map[time.Duration]string{
		20 * time.Second:           "less than a minute",
		5 * time.Minute:            "5 min",
		26*time.Hour + time.Minute: "26 h 01 min",
		72 * time.Hour:             "3 days",
	}
	for d, want := range cases {
		if got := since(start.Add(d), start); got != want {
			t.Errorf("since %v = %q, want %q", d, got, want)
		}
	}

	if since(start, time.Time{}) != "unknown" {
		t.Error("a zero moment is not unknown")
	}
}

func TestCombinedStills(t *testing.T) {
	pi := fakeStills{cameras: map[string]error{"a": nil, "b": ErrCameraBusy}}
	server := fakeStills{cameras: map[string]error{"b": nil, "c": nil}}
	both := CombinedStills{Pi: pi, Server: server}

	for _, device := range []string{"a", "b", "c"} {
		if !both.Has(device) {
			t.Errorf("no camera for %s", device)
		}

		if _, err := both.Still(context.Background(), device, true); err != nil {
			t.Errorf("%s: %v (a Pi that fails falls back to the server)", device, err)
		}
	}

	if both.Has("d") {
		t.Error("a camera for d")
	}

	if _, err := both.Still(context.Background(), "d", true); !errors.Is(err, ErrNoCamera) {
		t.Errorf("d: %v", err)
	}

	if _, err := (CombinedStills{}).Still(context.Background(), "a", true); !errors.Is(err, ErrNoCamera) {
		t.Errorf("no sources: %v", err)
	}
}
