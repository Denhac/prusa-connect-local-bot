package domain

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// menuBot is a bot whose account half is the admin world: UADMIN is a linked
// admin, and U1 is nobody in particular.
func menuBot(t *testing.T) (*Bot, *world) {
	t.Helper()

	w := adminWorld(t)
	b := newBot(fakeFleet{printers: []Printer{{ID: "a", Name: "MK4S-1", Connected: true, State: "IDLE"}}}, &fakeChat{}, nil)
	b.cfg.Accounts = w.svc

	return b, w
}

// values are the choices of a window's first input.
func values(m Modal) []string {
	if len(m.Inputs) == 0 {
		return nil
	}

	out := make([]string, 0, len(m.Inputs[0].Choices))
	for _, c := range m.Inputs[0].Choices {
		out = append(out, c.Value)
	}

	return out
}

// openMenu runs /prusaconnect alone and answers the window it opened.
func openMenu(t *testing.T, b *Bot, user, channel string) Modal {
	t.Helper()

	ui := &fakeUI{}
	b.Handle(context.Background(), Request{User: user, Channel: channel}, ui)

	if len(ui.said) != 0 || len(ui.modals) != 1 {
		t.Fatalf("the menu said %+v and opened %+v", ui.said, ui.modals)
	}

	return ui.last()
}

// TestTheMenuShowsWhatThePersonMayRun lists the printer commands only in
// #bots and the admin commands only for an admin, on a page of their own.
func TestTheMenuShowsWhatThePersonMayRun(t *testing.T) {
	b, _ := menuBot(t)

	elsewhere := openMenu(t, b, "U1", "C0OTHER")
	if got := values(elsewhere); !slices.Equal(got, []string{"signup", "password", "whoami", "link", "help", "bot"}) {
		t.Errorf("a member elsewhere sees %v", got)
	}

	if !strings.Contains(strings.Join(elsewhere.Lines, " "), "in #bots") || elsewhere.Callback != menuPick ||
		!elsewhere.Inputs[0].One || elsewhere.Meta != "C0OTHER" {
		t.Errorf("the menu is %+v", elsewhere)
	}

	if got := values(openMenu(t, b, "U1", bots)); len(got) != 8 || got[0] != "status" || slices.Contains(got, menuAdmins) {
		t.Errorf("a member in #bots sees %v", got)
	}

	admin := values(openMenu(t, b, "UADMIN", bots))
	if len(admin) > maxChoices || admin[len(admin)-1] != menuAdmins {
		t.Fatalf("an admin in #bots sees %v", admin)
	}

	ui := &fakeUI{}
	b.Interact(context.Background(), Interaction{User: "UADMIN", Callback: menuPick, ModalID: "V1", Meta: bots,
		Picked: map[string][]string{"command": {menuAdmins}}}, ui)

	if got := values(ui.last()); !slices.Equal(got, []string{"suspend", "unsuspend", "lookup", "admin", "unadmin", "lock", "unlock", "backup"}) {
		t.Errorf("the admin page lists %v", got)
	}
}

// menuChoose submits the menu with a command picked.
func menuChoose(b *Bot, user, channel, command string) *fakeUI {
	ui := &fakeUI{}
	b.Interact(context.Background(), Interaction{User: user, Callback: menuPick, ModalID: "V1", Meta: channel,
		Picked: map[string][]string{"command": {command}}}, ui)

	return ui
}

// TestTheMenuAnswersInItsWindow shows a command's message in the window, and
// a command's own window in its place.
func TestTheMenuAnswersInItsWindow(t *testing.T) {
	b, _ := menuBot(t)

	ui := menuChoose(b, "U1", bots, "bot")
	if len(ui.said) != 0 || ui.last().Title != "Printer bot" || len(ui.last().Fields) == 0 {
		t.Errorf("bot said %+v and showed %+v", ui.said, ui.modals)
	}

	if picker := menuChoose(b, "U1", bots, "status").last(); picker.Callback != statusPick || len(values(picker)) != 1 {
		t.Errorf("status showed %+v", picker)
	}

	if help := menuChoose(b, "U1", "C0OTHER", "help").last(); len(help.Groups) == 0 {
		t.Errorf("help showed %+v", help)
	}

	// The window was closed: the answer goes the way the UI answers.
	gone := &fakeUI{updateErr: errors.New("not_found")}
	b.Interact(context.Background(), Interaction{User: "U1", Callback: menuPick, ModalID: "V1", Meta: bots,
		Picked: map[string][]string{"command": {"whoami"}}}, gone)

	if len(gone.said) != 1 {
		t.Errorf("with the window gone it said %+v", gone.said)
	}
}

// TestTheMenuAsksForWords asks who a command is about, and runs it with the
// person picked or typed.
func TestTheMenuAsksForWords(t *testing.T) {
	b, w := menuBot(t)
	ctx := context.Background()

	asks := menuChoose(b, "UADMIN", bots, "lookup").last()
	if asks.Callback != menuRun || asks.Meta != bots+"\nlookup" || len(asks.Inputs) != 2 || !asks.Inputs[0].Person {
		t.Fatalf("lookup asked %+v", asks)
	}

	run := func(picked map[string][]string, inputs map[string]string) *fakeUI {
		ui := &fakeUI{}
		b.Interact(ctx, Interaction{User: "UADMIN", Callback: menuRun, ModalID: "V1", Meta: asks.Meta,
			Picked: picked, Inputs: inputs}, ui)

		return ui
	}

	if ui := run(nil, map[string]string{"who-typed": " abcd "}); fieldOf(ui.last().Message, "Member code") != "ABCD" || len(ui.said) != 0 {
		t.Errorf("lookup by code showed %+v and said %+v", ui.last(), ui.said)
	}

	// A person picked arrives as a mention, which lookup reads as their
	// Slack user (the world's own users have ids Slack never makes).
	if got := linesOf(run(map[string][]string{"who": {"U0NOBODY"}}, map[string]string{"who-typed": "abcd"}).last()); got != "No member matches <@U0NOBODY>." {
		t.Errorf("lookup of a person picked: %q", got)
	}

	if got := linesOf(run(nil, nil).last()); !strings.Contains(got, "Pick someone") {
		t.Errorf("nobody named: %q", got)
	}

	backup := menuChoose(b, "UADMIN", bots, "backup").last()
	if backup.Callback != menuRun || !backup.Inputs[0].One || !slices.Equal(values(backup), []string{"make", "list"}) {
		t.Errorf("backup asked %+v", backup)
	}

	w.svc.cfg.Backups = &fakeBackups{made: []Backup{{ID: "b1", Files: 2}}}

	ui := &fakeUI{}
	b.Interact(ctx, Interaction{User: "UADMIN", Callback: menuRun, ModalID: "V1", Meta: bots + "\nbackup",
		Picked: map[string][]string{"what": {"list"}}}, ui)

	if got := linesOf(ui.last()) + fieldsOf(ui.last()); !strings.Contains(got, "b1") {
		t.Errorf("backup list showed %+v", ui.last())
	}
}

func fieldsOf(m Modal) string {
	var b strings.Builder
	for _, f := range m.Fields {
		b.WriteString(f.Label + " " + f.Value + " ")
	}

	return b.String()
}

// TestAButtonInAWindowAnswersThere answers a click on a button the menu's
// window shows in that window, not in a message.
func TestAButtonInAWindowAnswersThere(t *testing.T) {
	b, _ := menuBot(t)

	ui := &fakeUI{}
	b.Interact(context.Background(), Interaction{User: "UADMIN", Action: "suspend-confirm", Value: "stale", ModalID: "V1"}, ui)

	if len(ui.said) != 0 || !strings.Contains(linesOf(ui.last()), "expired") {
		t.Errorf("the click said %+v and showed %+v", ui.said, ui.modals)
	}

	message := &fakeUI{}
	b.Interact(context.Background(), Interaction{User: "UADMIN", Action: "suspend-confirm", Value: "stale"}, message)

	if len(message.said) != 1 || len(message.modals) != 0 {
		t.Errorf("a click in a message said %+v and showed %+v", message.said, message.modals)
	}
}

// TestTheMenuWithoutAWindowIsHelp answers help when no window can be opened.
func TestTheMenuWithoutAWindowIsHelp(t *testing.T) {
	b, _ := menuBot(t)

	ui := &fakeUI{openErr: errors.New("no trigger")}
	b.Handle(context.Background(), Request{User: "U1", Channel: bots, Text: "  "}, ui)

	if len(ui.said) != 1 || len(ui.said[0].Groups) == 0 {
		t.Errorf("without a window it said %+v", ui.said)
	}
}

// TestEveryMenuPageFits keeps each page within what Slack draws as radio
// buttons, for the widest audience.
func TestEveryMenuPageFits(t *testing.T) {
	b, _ := menuBot(t)

	for _, admins := range []bool{false, true} {
		if n := len(values(b.menuWindow(bots, true, admins))); n > maxChoices {
			t.Errorf("a menu page has %d choices; Slack draws at most %d as radio buttons", n, maxChoices)
		}
	}
}
