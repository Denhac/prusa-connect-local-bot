package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"
)

// Request is one command as a person typed it.
type Request struct {
	// User is the chat platform's ID of the person.
	User string
	// Channel is where they typed it.
	Channel string
	// Text is what followed the slash command.
	Text string
}

// BotConfig is what the command handler is built from.
type BotConfig struct {
	Fleet  Fleet
	Stills Stills
	// Chat posts into the channel, for a status people share. Nil before
	// Slack is set up.
	Chat   Chat
	Health func() Health
	Now    func() time.Time
	// StatusChannel is #bots, where the member commands answer.
	StatusChannel string
	// Byline is who a print names and what they did, as its start post says it.
	// Nil while no status messages are posted.
	Byline func(job string) (Byline, bool)
	// Directory names a chat user without mentioning them.
	Directory Directory
	// Accounts is the account half, nil while account features are off.
	Accounts *AccountsService
	// Log takes what went wrong behind a short answer. Nil logs nothing.
	Log *slog.Logger
}

// Bot answers commands. It holds the ports it reads, and nothing of Slack.
type Bot struct {
	cfg BotConfig
}

// NewBot builds the command handler.
func NewBot(cfg BotConfig) *Bot {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}

	return &Bot{cfg: cfg}
}

// The time limits of the commands that read the fleet or a camera.
const (
	// stillTimeout bounds the pictures of one answer, taken and posted.
	stillTimeout = 20 * time.Second
	jobsSince    = 30 * 24 * time.Hour
	jobsShown    = 10
)

// help is the list of commands, with the admin ones for an admin.
func (b *Bot) help(ctx context.Context, r Request, _ []string, _ UI) Message {
	return Help(b.isAdmin(ctx, r.User))
}

// about is how the bot itself is doing.
func (b *Bot) about(ctx context.Context, _ Request, _ []string, _ UI) Message {
	return BotStatus(ctx, b.cfg.Health(), b.cfg.Fleet, b.cfg.Now())
}

// isAdmin is whether the server confirms that the person is an admin now.
func (b *Bot) isAdmin(ctx context.Context, user string) bool {
	return b.cfg.Accounts != nil && b.cfg.Accounts.IsAdmin(ctx, user)
}

// Interact answers a click or a window's submit.
func (b *Bot) Interact(ctx context.Context, it Interaction, ui UI) {
	if it.Action != "" && it.ModalID != "" {
		ui = inWindow{ui: ui, id: it.ModalID} // a button in a window answers there
	}

	switch it.Callback {
	case menuPick:
		b.menuPicked(ctx, it, ui)

		return
	case menuRun:
		b.menuRan(ctx, it, ui)

		return
	}

	if a := b.cfg.Accounts; a != nil {
		switch {
		case it.Action == linkConfirm:
			a.LinkConfirm(ctx, it, ui)

			return
		case it.Callback == signupName, it.Callback == signupReplace:
			a.SignupSubmit(ctx, it, ui)

			return
		}
	}

	// Blocking every account on a printer takes longer than a command may.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockWait)
	defer cancel()

	if name, ok := strings.CutSuffix(it.Action, confirmSuffix); ok {
		if c, known := Lookup(name); known && c.confirmed != nil && b.cfg.Accounts != nil {
			_ = ui.Respond(ctx, b.confirmed(ctx, c, it))
		}

		return
	}

	if name, ok := strings.CutSuffix(it.Callback, pickSuffix); ok {
		if c, known := Lookup(name); known && c.picked != nil && (b.cfg.Accounts != nil || !c.needsAccounts()) {
			tell(ctx, ui, it.ModalID, b.picked(ctx, c, it, ui))
		}
	}
}

// confirmed goes on with a command after the click on its button, which must
// be the asking admin's, in time, and they still an admin.
func (b *Bot) confirmed(ctx context.Context, c Command, it Interaction) Message {
	asked, ok := b.cfg.Accounts.takeConfirm(it, c.Name)
	if !ok {
		return say("That request has expired. Run it again.")
	}

	if refusal, ok := b.cfg.Accounts.admin(ctx, it.User); !ok {
		return refusal
	}

	return c.confirmed(b, ctx, it.User, asked)
}

// picked answers a command's window of printers.
func (b *Bot) picked(ctx context.Context, c Command, it Interaction, ui UI) Modal {
	if c.Who == Admins {
		if refusal, ok := b.cfg.Accounts.admin(ctx, it.User); !ok {
			return window(menuTitle, refusal.Lines...)
		}
	}

	return c.picked(b, ctx, it, ui)
}

// Handle answers one command through its UI.
func (b *Bot) Handle(ctx context.Context, r Request, ui UI) {
	if m := b.answer(ctx, r, ui); !m.empty() {
		_ = ui.Respond(ctx, m) // a failed answer has nowhere else to go
	}
}

func (b *Bot) answer(ctx context.Context, r Request, ui UI) Message {
	if strings.TrimSpace(r.Text) == "" {
		return b.menu(ctx, r, ui)
	}

	name, args := Parse(r.Text)

	c, known := Lookup(name)
	if !known {
		return Unknown(name)
	}

	if c.Who == InBots {
		switch {
		case b.cfg.StatusChannel == "":
			return say("The bot has no status channel set yet, so " + SlashCommand + " " + name + " is off.")
		case r.Channel != b.cfg.StatusChannel:
			return say("Use " + SlashCommand + " " + name + " in #bots, the members' channel.")
		}
	}

	if c.needsAccounts() && b.cfg.Accounts == nil {
		return say("Account features are off: the bot has no sign-in to the printer server yet.")
	}

	return c.run(b, ctx, r, args, ui)
}

// printers reads the fleet for a command, sorted by name.
func (b *Bot) printers(ctx context.Context) ([]Printer, error) {
	ctx, cancel := context.WithTimeout(ctx, fleetTimeout)
	defer cancel()

	printers, err := b.cfg.Fleet.Printers(ctx)
	if err != nil {
		return nil, err
	}

	sort.Slice(printers, func(i, j int) bool {
		return strings.ToLower(printers[i].Label()) < strings.ToLower(printers[j].Label())
	})

	return printers, nil
}

// What a command says when the fleet does not answer, or answers with nothing.
const (
	cannotRead = "The bot cannot read the printers right now. Try again in a moment."
	noPrinters = "The bot can see no printers."
)

// openPicker opens a window that says wait, at once because it must open within
// a few seconds of the command, and then shows in it what fill answers. It is
// false when no window can be opened.
func openPicker(ctx context.Context, ui UI, title, wait string, fill func() Modal) bool {
	id, err := ui.OpenModal(ctx, window(title, wait))
	if err != nil {
		return false
	}

	tell(ctx, ui, id, fill())

	return true
}

// printerBoxes is the field with a box to tick for each printer.
func printerBoxes(label string, printers []Printer) Input {
	in := Input{ID: "printers", Label: label}
	for _, p := range printers {
		in.Choices = append(in.Choices, Choice{Value: p.ID, Label: p.Label(), Detail: printerState(p)})
	}

	return in
}

// ticked are those of some printers whose boxes were ticked, in their order.
func ticked(printers []Printer, it Interaction) []Printer {
	var out []Printer // a new slice: the fleet's own is never written

	for _, p := range printers {
		if slices.Contains(it.Picked["printers"], p.ID) {
			out = append(out, p)
		}
	}

	return out
}

// pick finds the printer a person named: by its name, its id, or the start of
// its name when only one starts that way.
func pick(printers []Printer, name string) (Printer, Message, bool) {
	want := strings.ToLower(name)

	for _, p := range printers {
		if strings.ToLower(p.Label()) == want || p.ID == name {
			return p, Message{}, true
		}
	}

	var starts []Printer

	for _, p := range printers {
		if strings.HasPrefix(strings.ToLower(p.Label()), want) {
			starts = append(starts, p)
		}
	}

	if len(starts) == 1 {
		return starts[0], Message{}, true
	}

	names := make([]string, 0, len(printers))
	for _, p := range printers {
		names = append(names, p.Label())
	}

	return Printer{}, say("There is no printer \""+name+"\".", "The printers are: "+strings.Join(names, ", ")+"."), false
}

// statusTitle is the title of status's windows, and statusPick the callback of
// the one that picks printers.
const (
	statusTitle = "Printer status"
	statusPick  = "status" + pickSuffix
)

// status opens a window to pick printers when typed alone. A printer's name
// still answers at once, for people who type it, and with no window to open the
// answer is for every printer.
func (b *Bot) status(ctx context.Context, r Request, args []string, ui UI) Message {
	if len(args) == 0 && openPicker(ctx, ui, statusTitle, "Reading the printers…", func() Modal { return b.statusPicker(ctx, r) }) {
		return Message{}
	}

	printers, refusal, ok := b.named(ctx, args)
	if !ok {
		return refusal
	}

	return b.statusOf(ctx, printers)
}

// named are the printers a typed command is about: the one its words name, or
// all of them when it has none.
func (b *Bot) named(ctx context.Context, args []string) ([]Printer, Message, bool) {
	printers, err := b.printers(ctx)

	switch {
	case err != nil:
		return nil, say(cannotRead), false
	case len(printers) == 0:
		return nil, say(noPrinters), false
	case len(args) == 0:
		return printers, Message{}, true
	}

	p, refusal, ok := pick(printers, strings.Join(args, " "))

	return []Printer{p}, refusal, ok
}

// statusOf is the answer for some printers.
func (b *Bot) statusOf(ctx context.Context, printers []Printer) Message {
	msg := Message{Title: "Printers"}

	for _, p := range printers {
		msg.Cards = append(msg.Cards, b.statusCard(ctx, p))
	}

	return msg
}

// statusPicker is the window with a box for each printer, and one to post the
// answer, which starts ticked.
func (b *Bot) statusPicker(ctx context.Context, r Request) Modal {
	printers, refusal, ok := b.named(ctx, nil)
	if !ok {
		return window(statusTitle, refusal.Lines...)
	}

	m := window(statusTitle, "Choose the printers to look at.")
	m.Inputs = []Input{printerBoxes("Printers", printers)}
	m.Callback, m.Submit, m.Meta = statusPick, "Show", r.Channel

	if b.cfg.Chat != nil {
		label := "Post the answer in #bots for everyone"
		if len(b.withCamera(printers)) > 0 {
			label += ", with camera pictures"
		}

		m.Inputs = append(m.Inputs, Input{
			ID: "post", Label: "Share", Optional: true,
			Choices: []Choice{{Value: "post", Label: label, Ticked: true}},
		})
	}

	return m
}

// statusPicked answers the window: the ticked printers' status, in the window
// or posted in #bots with a picture from each one's camera.
func (b *Bot) statusPicked(ctx context.Context, it Interaction, ui UI) Modal {
	printers, err := b.printers(ctx)
	if err != nil {
		return window(statusTitle, cannotRead)
	}

	printers = ticked(printers, it)
	if len(printers) == 0 {
		return window(statusTitle, "Those printers are gone. Run "+SlashCommand+" status again.")
	}

	msg := b.statusOf(ctx, printers)

	if len(it.Picked["post"]) == 0 || b.cfg.Chat == nil {
		m := window(statusTitle)
		m.Cards = msg.Cards

		return m
	}

	// The window was opened from the status channel, and posts only there.
	if !b.inBots(it.Meta) {
		return window(statusTitle, "The bot posts printer status only in #bots.")
	}

	if _, err := b.cfg.Chat.Post(ctx, it.Meta, msg); err != nil {
		b.cfg.Log.Warn("could not post the status", "error", err)

		if errors.Is(err, ErrNotInChannel) {
			return window(statusTitle, "The bot is not in #bots, so it cannot post there. Invite it with /invite and the bot's name.")
		}

		return window(statusTitle, "The bot could not post in #bots. Try again in a moment.")
	}

	lines := []string{"Posted in #bots."}

	if withCamera := b.withCamera(printers); len(withCamera) > 0 {
		// The pictures take a while, and the status is there already. Only the
		// window says so: the last answer is enough for someone who closed it.
		_ = ui.UpdateModal(ctx, it.ModalID, window(statusTitle, "Posted in #bots. Adding the camera pictures…"))

		lines = append(lines, b.postStills(ctx, it.Meta, withCamera)...)
	}

	return window(statusTitle, lines...)
}

// statusCard is one printer: its state, then a line each for a lock, its
// print and whose it is, the question on its screen and its heaters, where there is something
// to say.
func (b *Bot) statusCard(ctx context.Context, p Printer) Card {
	card := Card{Title: p.Label()}
	card.Icon, card.State = stateLook(p)

	if b.cfg.Accounts != nil {
		if l, ok := b.cfg.Accounts.LockOf(p.ID); ok && !l.Lifting {
			line := "🔒 Locked for admins"
			if l.Reason != "" {
				line += ": " + l.Reason
			}

			card.Lines = append(card.Lines, line)
		}
	}

	if !p.Connected {
		return card
	}

	if current, _, err := b.cfg.Fleet.Jobs(ctx, p.ID); err == nil && current != nil {
		progress := fmt.Sprintf("%s %.0f%%", bar(current.Progress), current.Progress)
		if current.TimeRemaining > 0 {
			progress += " · " + span(current.TimeRemaining) + " left"
		}

		card.Lines = append(card.Lines, glanceName(fileName(*current)), progress)

		if whose := b.whose(ctx, current.ID); whose != "" {
			card.Lines = append(card.Lines, whose)
		}
	}

	if p.Dialog != nil && p.Dialog.Title != "" {
		card.Lines = append(card.Lines, "Asking: "+p.Dialog.Title)
	}

	if heat := heaters(p); heat != "" {
		card.Lines = append(card.Lines, heat)
	}

	return card
}

// whose is a print's byline as plain text, such as "Started by Example", or
// nothing when it names nobody. It gives a chat user's display name and never
// a mention, so looking at the printers notifies nobody.
func (b *Bot) whose(ctx context.Context, job string) string {
	if b.cfg.Byline == nil {
		return ""
	}

	by, ok := b.cfg.Byline(job)
	if !ok {
		return ""
	}

	name := by.Who.Name

	if by.Who.Chat != "" && b.cfg.Directory != nil {
		if n, err := b.cfg.Directory.Name(ctx, by.Who.Chat); err == nil && n != "" {
			name = n
		}
	}

	if name == "" {
		return ""
	}

	return by.Text + " " + name
}

// jobsTitle is the title of jobs' windows and answers, and jobsPick the callback
// of the one that picks printers.
const (
	jobsTitle = "Last prints"
	jobsPick  = "jobs" + pickSuffix
)

// jobs opens a window to tick printers when typed alone, even with one
// printer. A printer's name still answers at once, and with no window to open
// the answer is for every printer.
func (b *Bot) jobs(ctx context.Context, r Request, args []string, ui UI) Message {
	if len(args) == 0 && openPicker(ctx, ui, jobsTitle, "Reading the printers…", func() Modal { return b.jobsPicker(ctx, r) }) {
		return Message{}
	}

	printers, refusal, ok := b.named(ctx, args)
	if !ok {
		return refusal
	}

	return b.jobsOf(ctx, printers)
}

// jobsPicker is the window with a box for each printer.
func (b *Bot) jobsPicker(ctx context.Context, r Request) Modal {
	printers, refusal, ok := b.named(ctx, nil)
	if !ok {
		return window(jobsTitle, refusal.Lines...)
	}

	m := window(jobsTitle, "Choose the printers whose last prints to show.")
	m.Inputs = []Input{printerBoxes("Printers", printers)}
	m.Callback, m.Submit, m.Meta = jobsPick, "Show", r.Channel

	return m
}

// jobsPicked shows the ticked printers' last prints in the window.
func (b *Bot) jobsPicked(ctx context.Context, it Interaction, _ UI) Modal {
	printers, err := b.printers(ctx)
	if err != nil {
		return window(jobsTitle, cannotRead)
	}

	printers = ticked(printers, it)
	if len(printers) == 0 {
		return window(jobsTitle, "Those printers are gone. Run "+SlashCommand+" jobs again.")
	}

	return window(jobsTitle, b.jobsOf(ctx, printers).Lines...)
}

// jobsOf is the last prints of some printers, newest first.
func (b *Bot) jobsOf(ctx context.Context, printers []Printer) Message {
	now := b.cfg.Now()

	type ended struct {
		printer string
		job     Job
	}

	var (
		all    []ended
		failed []string
	)

	for _, p := range printers {
		readCtx, cancel := context.WithTimeout(ctx, fleetTimeout)
		history, err := b.cfg.Fleet.History(readCtx, p.ID, now.Add(-jobsSince), jobsShown)
		cancel()

		if err != nil {
			b.cfg.Log.Warn("could not read a printer's print history", "printer", p.ID, "error", err)
			failed = append(failed, p.Label())

			continue
		}

		for _, j := range history {
			all = append(all, ended{p.Label(), j})
		}
	}

	if len(all) == 0 {
		if len(failed) > 0 {
			return say("The bot cannot read the print history of " + strings.Join(failed, ", ") + " right now. Try again in a moment.")
		}

		return say("No prints ended in the last 30 days.")
	}

	sort.Slice(all, func(i, j int) bool { return all[i].job.Ended.After(all[j].job.Ended) })

	msg := Message{Title: jobsTitle}

	for _, e := range all[:min(len(all), jobsShown)] {
		line := outcomeIcon(e.job.Outcome) + " " + e.printer + " · " + fileName(e.job)
		if d := took(e.job); d > 0 {
			line += " · " + span(d)
		}

		msg.Lines = append(msg.Lines, line+" · "+clock(e.job.Ended, now))
	}

	if len(failed) > 0 {
		msg.Lines = append(msg.Lines, "The bot cannot read the print history of "+strings.Join(failed, ", ")+" right now.")
	}

	return msg
}

// withCamera is those of some printers that have a camera.
func (b *Bot) withCamera(printers []Printer) []Printer {
	if b.cfg.Stills == nil {
		return nil
	}

	var with []Printer

	for _, p := range printers {
		if b.cfg.Stills.Has(p.ID) {
			with = append(with, p)
		}
	}

	return with
}

// postStills posts a picture from each printer's camera in the channel, in
// the printers' order, and answers a line for each one it could not post. The
// cameras are asked all at once, so a slow one holds up the rest less, and
// stillTimeout bounds them all together.
func (b *Bot) postStills(ctx context.Context, channel string, printers []Printer) []string {
	ctx, cancel := context.WithTimeout(ctx, stillTimeout)
	defer cancel()

	type still struct {
		jpeg []byte
		err  error
	}

	taken := make([]chan still, len(printers))

	for i, p := range printers {
		taken[i] = make(chan still, 1)

		go func() {
			jpeg, err := b.cfg.Stills.Still(ctx, p.ID)
			taken[i] <- still{jpeg, err}
		}()
	}

	var failed []string

	for i, p := range printers {
		s := <-taken[i]
		if line := b.postStill(ctx, channel, p, s.jpeg, s.err); line != "" {
			failed = append(failed, line)
		}
	}

	return failed
}

// postStill posts one printer's picture, or the error its camera gave. It
// answers what went wrong, in words, or nothing.
func (b *Bot) postStill(ctx context.Context, channel string, p Printer, jpeg []byte, err error) string {
	switch {
	case errors.Is(err, ErrNoCamera):
		return p.Label() + " has no camera set up."
	case errors.Is(err, ErrCameraBusy):
		return p.Label() + "'s camera has no recent picture. Someone may be watching live view; try again later."
	case errors.Is(err, ErrNoPicture):
		return p.Label() + "'s camera has not sent a picture yet."
	case err != nil:
		b.cfg.Log.Warn("could not get a still", "printer", p.ID, "error", err)

		return "The bot could not get a picture from " + p.Label() + "'s camera."
	}

	title := p.Label() + " at " + clock(b.cfg.Now(), b.cfg.Now())
	if err := b.cfg.Chat.Upload(ctx, channel, "", jpeg, title); err != nil {
		b.cfg.Log.Warn("could not post a still", "printer", p.ID, "bytes", len(jpeg), "error", err)

		return "The bot could not post the picture of " + p.Label() + "."
	}

	return ""
}

// printerState is a printer's state in a word, for a box to tick.
func printerState(p Printer) string {
	if !p.Connected {
		return "offline"
	}

	if p.State == "" {
		return "online"
	}

	return strings.ToLower(p.State)
}
