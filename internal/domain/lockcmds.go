package domain

import (
	"context"
	"maps"
	"slices"
	"strings"
)

// The lock and unlock commands (docs/design.md, "Locking printers"). Typed with
// a printer's name, each asks for a click on a button. Alone, which is how the
// admin menu runs them, each opens a window with a box to tick for each
// printer. The work is the account service's, in locks.go.

// The windows' callbacks.
const (
	lockPick   = "lock-pick"
	unlockPick = "unlock-pick"
)

// What every lock question says the lock does and does not do.
const lockMeans = "Only admins can use a locked printer on the printer server. Everyone else loses it from their " +
	"printer list until it is unlocked. A print running now goes on, and the lock does not reach the printer's " +
	"own screen or USB stick."

// lock asks to lock one printer, or opens the window to tick several.
func (b *Bot) lock(ctx context.Context, a *AccountsService, r Request, args []string, ui UI) Message {
	if len(args) == 0 {
		// The window opens before anything slow: it must within a few seconds.
		if id, err := ui.OpenModal(ctx, window("Lock printers", "Reading the printers…")); err == nil {
			m := b.lockWindow(ctx, a, r)
			show(ctx, ui, id, m, plainOf(m))

			return Message{}
		}

		if refusal, ok := a.admin(ctx, r.User); !ok {
			return refusal
		}

		return b.lockList(a.Locks()) // no window: the list
	}

	if refusal, ok := a.admin(ctx, r.User); !ok {
		return refusal
	}

	if !a.LocksOn() {
		return say(capitalize(errLocksOff.Error()) + ".")
	}

	printers, err := b.printers(ctx)
	if err != nil {
		return say("The bot cannot read the printers right now. Try again in a moment.")
	}

	p, rest, refusal, ok := pickLeading(printers, args)
	if !ok {
		return refusal
	}

	if l, locked := a.LockOf(p.ID); locked && !l.Lifting {
		return say(p.Label() + " is locked already, " + lockedLine(l, b.cfg.Now()) + ".")
	}

	reason := strings.Join(rest, " ")
	token := a.ask(confirmation{op: "lock", code: p.ID, name: p.Label(), reason: reason, admin: r.User})

	question := "Lock " + p.Label() + "?"
	if reason != "" {
		question = "Lock " + p.Label() + " (" + reason + ")?"
	}

	lines := []string{question, lockMeans}
	if strings.EqualFold(p.State, "printing") {
		lines = append(lines, p.Label()+" is printing now; that print goes on.")
	}

	return Message{
		Lines:   lines,
		Buttons: []Button{{Action: "lock-confirm", Value: token, Label: "Lock", Danger: true}},
	}
}

// lockWindow is the window that locks printers: a box for each printer that
// is not locked, and the locked ones listed. A refusal is a window too.
func (b *Bot) lockWindow(ctx context.Context, a *AccountsService, r Request) Modal {
	if refusal, ok := a.admin(ctx, r.User); !ok {
		return window("Lock printers", refusal.Lines...)
	}

	if !a.LocksOn() {
		return window("Lock printers", capitalize(errLocksOff.Error())+".")
	}

	printers, err := b.printers(ctx)
	if err != nil {
		return window("Lock printers", "The bot cannot read the printers right now. Try again in a moment.")
	}

	now := b.cfg.Now()
	locks := a.Locks()

	var (
		choices []Choice
		locked  []Field
	)

	for _, p := range printers {
		if l, ok := locks[p.ID]; ok && !l.Lifting {
			locked = append(locked, Field{Label: p.Label(), Value: lockedLine(l, now)})
		} else {
			choices = append(choices, Choice{Value: p.ID, Label: p.Label(), Detail: printerState(p)})
		}
	}

	m := Modal{Title: "Lock printers", Fields: locked}

	switch {
	case len(printers) == 0:
		m.Lines = []string{"The bot can see no printers."}
	case len(choices) == 0:
		m.Lines = []string{"Every printer is locked. " + SlashCommand + " unlock lets members use one again."}
	default:
		m.Lines = []string{"Choose the printers to lock.", lockMeans}
		if len(locked) > 0 {
			m.Lines = append(m.Lines, "Locked now:")
		}

		m.Inputs = []Input{
			{ID: "printers", Label: "Printers to lock", Choices: choices},
			{ID: "reason", Label: "Reason", Optional: true,
				Hint: "Such as the class, or the maintenance being done. It is posted in #bots with the lock."},
		}
		m.Callback, m.Submit = lockPick, "Lock"
	}

	return m
}

// lockList lists the locks, for an answer with no window.
func (b *Bot) lockList(locks map[string]Lock) Message {
	if len(locks) == 0 {
		return say("No printer is locked. " + SlashCommand + " lock <printer> locks one.")
	}

	msg := Message{Title: "Locked printers"}

	for _, id := range slices.Sorted(maps.Keys(locks)) {
		msg.Fields = append(msg.Fields, Field{Label: locks[id].Name, Value: lockedLine(locks[id], b.cfg.Now())})
	}

	return msg
}

// lockConfirm is the click on "Lock".
func (b *Bot) lockConfirm(ctx context.Context, a *AccountsService, it Interaction, ui UI) {
	c, ok := a.takeConfirm(it, "lock")
	if !ok {
		_ = ui.Respond(ctx, say("That request has expired. Run it again."))

		return
	}

	if refusal, ok := a.admin(ctx, it.User); !ok {
		_ = ui.Respond(ctx, refusal)

		return
	}

	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockWait)
	defer cancel()

	line, locked := a.lockPrinter(work, it.User, c.code, c.name, c.reason)
	_ = ui.Respond(work, say(line))

	if locked {
		b.announceLock(work, it.User, c.name, c.reason)
	}
}

// lockPicked locks the printers ticked in the window. It works, and answers,
// on a clock of its own: blocking every account takes longer than a command.
func (b *Bot) lockPicked(ctx context.Context, a *AccountsService, it Interaction, ui UI) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockWait)
	defer cancel()

	answer := func(lines ...string) {
		m := Modal{Title: "Lock printers", Lines: lines}
		show(ctx, ui, it.ModalID, m, plainOf(m))
	}

	if refusal, ok := a.admin(ctx, it.User); !ok {
		answer(refusal.Lines...)

		return
	}

	printers, err := b.printers(ctx)
	if err != nil {
		answer("The bot cannot read the printers right now. Try again in a moment.")

		return
	}

	reason := strings.Join(strings.Fields(it.Inputs["reason"]), " ")

	var lines []string

	for _, p := range printers {
		if !slices.Contains(it.Picked["printers"], p.ID) {
			continue
		}

		line, locked := a.lockPrinter(ctx, it.User, p.ID, p.Label(), reason)
		lines = append(lines, line)

		if locked {
			b.announceLock(ctx, it.User, p.Label(), reason)
		}
	}

	if len(lines) == 0 {
		lines = []string{"Those printers are gone. Run " + SlashCommand + " lock again."}
	}

	answer(lines...)
}

// unlock asks to unlock one printer, or opens the window to tick several.
func (b *Bot) unlock(ctx context.Context, a *AccountsService, r Request, args []string, ui UI) Message {
	if len(args) == 0 {
		// The window opens before anything slow: it must within a few seconds.
		if id, err := ui.OpenModal(ctx, window("Unlock printers", "Reading the locks…")); err == nil {
			m := b.unlockWindow(ctx, a, r)
			show(ctx, ui, id, m, plainOf(m))

			return Message{}
		}
	}

	if refusal, ok := a.admin(ctx, r.User); !ok {
		return refusal
	}

	if !a.LocksOn() {
		return say(capitalize(errLocksOff.Error()) + ".")
	}

	locks := a.Locks()

	switch {
	case len(locks) == 0:
		return say("No printer is locked.")
	case len(args) == 0:
		return b.lockList(locks) // no window: the list
	}

	candidates := b.lockedPrinters(ctx, locks)

	p, _, ok := pick(candidates, strings.Join(args, " "))
	if !ok {
		names := make([]string, 0, len(candidates))
		for _, c := range candidates {
			names = append(names, c.Label())
		}

		return say("No locked printer is called \""+strings.Join(args, " ")+"\".",
			"The locked printers are: "+strings.Join(names, ", ")+".")
	}

	token := a.ask(confirmation{op: "unlock", code: p.ID, name: p.Label(), admin: r.User})

	return Message{
		Lines:   []string{"Unlock " + p.Label() + "? Members can use it again at once."},
		Buttons: []Button{{Action: "unlock-confirm", Value: token, Label: "Unlock"}},
	}
}

// lockedPrinters are the locked printers, by their names in the fleet now, or
// the names they had when locked for one the fleet no longer lists.
func (b *Bot) lockedPrinters(ctx context.Context, locks map[string]Lock) []Printer {
	names := map[string]string{}

	if printers, err := b.printers(ctx); err == nil {
		for _, p := range printers {
			names[p.ID] = p.Label()
		}
	}

	out := make([]Printer, 0, len(locks))

	for id, l := range locks {
		name := names[id]
		if name == "" {
			name = l.Name
		}

		out = append(out, Printer{ID: id, Name: name})
	}

	slices.SortFunc(out, func(x, y Printer) int { return strings.Compare(strings.ToLower(x.Label()), strings.ToLower(y.Label())) })

	return out
}

// unlockWindow is the window with a box for each locked printer. A refusal is
// a window too.
func (b *Bot) unlockWindow(ctx context.Context, a *AccountsService, r Request) Modal {
	if refusal, ok := a.admin(ctx, r.User); !ok {
		return window("Unlock printers", refusal.Lines...)
	}

	if !a.LocksOn() {
		return window("Unlock printers", capitalize(errLocksOff.Error())+".")
	}

	locks := a.Locks()
	if len(locks) == 0 {
		return window("Unlock printers", "No printer is locked.")
	}

	locked := b.lockedPrinters(ctx, locks)

	choices := make([]Choice, 0, len(locked))
	for _, p := range locked {
		choices = append(choices, Choice{Value: p.ID, Label: p.Label(), Detail: lockedLine(locks[p.ID], b.cfg.Now())})
	}

	return Modal{
		Title:    "Unlock printers",
		Lines:    []string{"Choose the printers members may use again."},
		Inputs:   []Input{{ID: "printers", Label: "Locked printers", Choices: choices}},
		Callback: unlockPick, Submit: "Unlock",
	}
}

// unlockConfirm is the click on "Unlock".
func (b *Bot) unlockConfirm(ctx context.Context, a *AccountsService, it Interaction, ui UI) {
	c, ok := a.takeConfirm(it, "unlock")
	if !ok {
		_ = ui.Respond(ctx, say("That request has expired. Run it again."))

		return
	}

	if refusal, ok := a.admin(ctx, it.User); !ok {
		_ = ui.Respond(ctx, refusal)

		return
	}

	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockWait)
	defer cancel()

	line, was := a.unlockPrinter(work, it.User, c.code)
	_ = ui.Respond(work, say(line))

	if was {
		b.announceUnlock(work, it.User, c.name, a.NeedsOf(c.code))
	}
}

// unlockPicked unlocks the printers ticked in the window, on a clock of its
// own like lockPicked.
func (b *Bot) unlockPicked(ctx context.Context, a *AccountsService, it Interaction, ui UI) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockWait)
	defer cancel()

	answer := func(lines ...string) {
		m := Modal{Title: "Unlock printers", Lines: lines}
		show(ctx, ui, it.ModalID, m, plainOf(m))
	}

	if refusal, ok := a.admin(ctx, it.User); !ok {
		answer(refusal.Lines...)

		return
	}

	var lines []string

	for _, p := range b.lockedPrinters(ctx, a.Locks()) {
		if !slices.Contains(it.Picked["printers"], p.ID) {
			continue
		}

		line, was := a.unlockPrinter(ctx, it.User, p.ID)
		lines = append(lines, line)

		if was {
			b.announceUnlock(ctx, it.User, p.Label(), a.NeedsOf(p.ID))
		}
	}

	if len(lines) == 0 {
		lines = []string{"Those printers are not locked any more."}
	}

	answer(lines...)
}

// announceLock tells #bots that a printer is locked, so members know why it
// left their printer list.
func (b *Bot) announceLock(ctx context.Context, admin, name, reason string) {
	line := "🔒 " + name + " is locked"
	if reason != "" {
		line += ": " + reason
	}

	b.announce(ctx, Message{
		Lines:  []string{line + ". Only admins can use it on the printer server until it is unlocked."},
		Byline: &Byline{Text: "Locked by", Who: Person{Chat: admin}},
	})
}

// announceUnlock tells #bots that members may use a printer again: those
// with the authorization it needs, when a rule names it.
func (b *Bot) announceUnlock(ctx context.Context, admin, name, needs string) {
	who := "Members"
	if needs != "" {
		who = "Members with " + needs
	}

	b.announce(ctx, Message{
		Lines:  []string{"🔓 " + name + " is unlocked. " + who + " can use it again."},
		Byline: &Byline{Text: "Unlocked by", Who: Person{Chat: admin}},
	})
}

func (b *Bot) announce(ctx context.Context, m Message) {
	if b.cfg.Chat == nil || b.cfg.StatusChannel == "" {
		return
	}

	if _, err := b.cfg.Chat.Post(ctx, b.cfg.StatusChannel, m); err != nil {
		b.cfg.Log.Warn("could not post a lock in the status channel", "error", err)
	}
}

// pickLeading finds the printer named by the first words, and answers the
// words after it. The longest run of words that is a printer's whole name or
// id wins, so a name with spaces needs no quotes. Failing that, the first word
// may be the start of one printer's name.
func pickLeading(printers []Printer, args []string) (Printer, []string, Message, bool) {
	for n := len(args); n >= 1; n-- {
		name := strings.Join(args[:n], " ")

		for _, p := range printers {
			if strings.EqualFold(p.Label(), name) || p.ID == name {
				return p, args[n:], Message{}, true
			}
		}
	}

	p, refusal, ok := pick(printers, args[0])

	return p, args[1:], refusal, ok
}
