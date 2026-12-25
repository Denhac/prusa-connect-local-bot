package domain

import (
	"context"
	"strings"
	"time"
)

// The menu is what /prusaconnect alone opens: a window with one choice for
// each command the person may run there. A command that takes words asks for
// them on a second page. The command then answers in that same window: its
// messages, its own windows and its buttons all replace the menu
// (docs/design.md, "The menu").

// The menu's windows.
const (
	// menuPick is the list of commands.
	menuPick = "menu"
	// menuRun is the page that asks a command's words.
	menuRun = "menu-run"
)

// The menu's choice that opens the admin commands. A list of choices takes
// at most maxChoices, so they are a page of their own.
const (
	menuAdmins = "menu-admins"
	maxChoices = 10
)

// menuTitle is the title of every window the menu shows.
const menuTitle = "Printer bot"

// adminTimeout bounds asking whether the person is an admin: the window must
// open within a few seconds of the command.
const adminTimeout = 1500 * time.Millisecond

// menu opens the menu, and answers help when no window can be opened.
func (b *Bot) menu(ctx context.Context, r Request, ui UI) Message {
	check, cancel := context.WithTimeout(ctx, adminTimeout)
	admin := b.cfg.Accounts != nil && b.cfg.Accounts.IsAdmin(check, r.User)

	cancel()

	if _, err := ui.OpenModal(ctx, b.menuWindow(r.Channel, admin, false)); err != nil {
		return Help(admin)
	}

	return Message{}
}

// inBots is whether a channel is #bots, where the printer commands answer.
func (b *Bot) inBots(channel string) bool {
	return b.cfg.StatusChannel != "" && channel == b.cfg.StatusChannel
}

// menuWindow is the list of commands: those of everyone, with the printer
// commands only in #bots, or the admin commands alone.
func (b *Bot) menuWindow(channel string, admin, admins bool) Modal {
	var choices []Choice

	for _, c := range Commands() {
		switch {
		case (c.Who == Admins) != admins:
			continue
		case c.Who == InBots && !b.inBots(channel):
			continue
		}

		choices = append(choices, Choice{Value: c.Name, Label: c.Name, Detail: c.Summary})
	}

	lines := []string{"Pick what to do."}

	if !admins {
		if admin {
			choices = append(choices, Choice{Value: menuAdmins, Label: "Admin commands…",
				Detail: "Suspend, look up, make admins, lock printers, back up."})
		}

		if !b.inBots(channel) && b.cfg.StatusChannel != "" {
			lines = append(lines, "The printer commands (status, jobs, snap) are in this menu in #bots.")
		}
	}

	return Modal{
		Title: menuTitle, Lines: lines,
		Inputs:   []Input{{ID: "command", Label: "Command", Choices: choices, One: true}},
		Callback: menuPick, Submit: "Next", Meta: channel,
		Footer: "You can also type " + SlashCommand + " and a command. " + SlashCommand + " help lists them.",
	}
}

// menuPicked answers the list: the admin page, the page that asks a
// command's words, or the command's answer.
func (b *Bot) menuPicked(ctx context.Context, it Interaction, ui UI) {
	picked := first(it.Picked["command"])
	w := inWindow{ui: ui, id: it.ModalID}

	if picked == menuAdmins {
		_ = ui.UpdateModal(ctx, it.ModalID, b.menuWindow(it.Meta, true, true))

		return
	}

	c, ok := Lookup(picked)
	if !ok {
		_ = w.Respond(ctx, say("Pick a command."))

		return
	}

	if len(c.Asks) > 0 {
		_ = ui.UpdateModal(ctx, it.ModalID, asksWindow(c, it.Meta))

		return
	}

	b.run(ctx, Request{User: it.User, Channel: it.Meta, Text: c.Name}, w)
}

// asksWindow asks the words a command takes. Its meta is the channel and the
// command.
func asksWindow(c Command, channel string) Modal {
	var inputs []Input

	for _, a := range c.Asks {
		switch a.Kind {
		case AskPerson:
			inputs = append(inputs,
				Input{ID: a.ID, Label: a.Label, Person: true, Optional: true, Hint: a.Hint},
				Input{ID: a.ID + "-typed", Label: "Or a username or member code", Optional: true})
		case AskText:
			inputs = append(inputs, Input{ID: a.ID, Label: a.Label, Hint: a.Hint, Optional: a.Optional})
		case AskOne:
			inputs = append(inputs, Input{ID: a.ID, Label: a.Label, Hint: a.Hint, Choices: a.Choices, One: true, Optional: a.Optional})
		}
	}

	return Modal{
		Title: menuTitle, Lines: []string{c.Summary},
		Inputs: inputs, Callback: menuRun, Submit: "Run", Meta: channel + "\n" + c.Name,
	}
}

// menuRan answers the page of a command's words: the command, run with them.
func (b *Bot) menuRan(ctx context.Context, it Interaction, ui UI) {
	channel, name, _ := strings.Cut(it.Meta, "\n")
	w := inWindow{ui: ui, id: it.ModalID}

	c, ok := Lookup(name)
	if !ok {
		_ = w.Respond(ctx, say("That command is gone. Run "+SlashCommand+" again."))

		return
	}

	words := []string{c.Name}

	for _, a := range c.Asks {
		switch a.Kind {
		case AskPerson:
			if user := first(it.Picked[a.ID]); user != "" {
				words = append(words, "<@"+user+">")
			} else if typed := strings.Fields(it.Inputs[a.ID+"-typed"]); len(typed) > 0 {
				words = append(words, typed[0])
			} else if !a.Optional {
				_ = w.Respond(ctx, say("Pick someone, or type their username or member code. Run "+SlashCommand+" again."))

				return
			}
		case AskText:
			words = append(words, strings.Fields(it.Inputs[a.ID])...)
		case AskOne:
			words = append(words, it.Picked[a.ID]...)
		}
	}

	b.run(ctx, Request{User: it.User, Channel: channel, Text: strings.Join(words, " ")}, w)
}

// run answers a command from the menu in its window.
func (b *Bot) run(ctx context.Context, r Request, w inWindow) {
	if m := b.answer(ctx, r, w); !m.empty() {
		_ = w.Respond(ctx, m)
	}
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}

	return values[0]
}

// inWindow is a UI that answers in an open window: a message becomes the
// window's content, and a command's own window replaces it. When the window
// is gone, a message is answered the way the UI under it answers.
type inWindow struct {
	ui UI
	id string
}

// Respond shows the message in the window.
func (w inWindow) Respond(ctx context.Context, m Message) error {
	if w.ui.UpdateModal(ctx, w.id, modalOf(m)) == nil {
		return nil
	}

	return w.ui.Respond(ctx, m) //nolint:wrapcheck // the UI's own error
}

// OpenModal shows the command's window in this one.
func (w inWindow) OpenModal(ctx context.Context, m Modal) (string, error) {
	if err := w.ui.UpdateModal(ctx, w.id, m); err != nil {
		return "", err //nolint:wrapcheck // the UI's own error
	}

	return w.id, nil
}

// UpdateModal replaces a window.
func (w inWindow) UpdateModal(ctx context.Context, id string, m Modal) error {
	return w.ui.UpdateModal(ctx, id, m) //nolint:wrapcheck // the UI's own error
}

// DM sends the person a direct message.
func (w inWindow) DM(ctx context.Context, m Message) error {
	return w.ui.DM(ctx, m) //nolint:wrapcheck // the UI's own error
}

// modalOf is a message drawn as a window. Its buttons stay buttons: a click
// in the window answers in the window.
func modalOf(m Message) Modal {
	title := m.Title
	if title == "" {
		title = menuTitle
	}

	return Modal{
		Title: title, Lines: m.Lines, Fields: m.Fields, Cards: m.Cards, Link: m.Link,
		Buttons: m.Buttons, Groups: m.Groups, Footer: m.Footer,
	}
}

// empty is a message with nothing to show.
func (m Message) empty() bool {
	return len(m.Lines) == 0 && len(m.Fields) == 0 && len(m.Cards) == 0 && m.Title == "" && len(m.Groups) == 0 && m.Link == ""
}
