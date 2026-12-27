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

// The windows' titles and callbacks.
const (
	lockTitle   = "Lock printers"
	unlockTitle = "Unlock printers"
	lockPick    = "lock" + pickSuffix
	unlockPick  = "unlock" + pickSuffix
)

// What every lock question says the lock does and does not do.
const lockMeans = "Only admins can use a locked printer on the printer server. Everyone else loses it from their " +
	"printer list until it is unlocked. A print running now goes on, and the lock does not reach the printer's " +
	"own screen or USB stick."

// mayLock refuses a person who is not an admin, and anyone while locking is
// off.
func (b *Bot) mayLock(ctx context.Context, user string) (Message, bool) {
	if refusal, ok := b.cfg.Accounts.admin(ctx, user); !ok {
		return refusal, false
	}

	if !b.cfg.Accounts.LocksOn() {
		return say(capitalize(errLocksOff.Error()) + "."), false
	}

	return Message{}, true
}

// lock asks to lock one printer, or opens the window to tick several.
func (b *Bot) lock(ctx context.Context, r Request, args []string, ui UI) Message {
	if len(args) == 0 && openPicker(ctx, ui, lockTitle, "Reading the printers…", func() Modal { return b.lockWindow(ctx, r) }) {
		return Message{}
	}

	if refusal, ok := b.mayLock(ctx, r.User); !ok {
		return refusal
	}

	if len(args) == 0 {
		return b.lockList(b.cfg.Accounts.Locks()) // no window: the list
	}

	printers, err := b.printers(ctx)
	if err != nil {
		return say(cannotRead)
	}

	p, rest, refusal, ok := pickLeading(printers, args)
	if !ok {
		return refusal
	}

	if l, locked := b.cfg.Accounts.LockOf(p.ID); locked && l.holds() {
		return say(p.Label() + " is locked already, " + lockedLine(l, b.cfg.Now()) + ".")
	}

	reason := strings.Join(rest, " ")

	question := "Lock " + p.Label() + "?"
	if reason != "" {
		question = "Lock " + p.Label() + " (" + reason + ")?"
	}

	lines := []string{question, lockMeans}
	if strings.EqualFold(p.State, "printing") {
		lines = append(lines, p.Label()+" is printing now; that print goes on.")
	}

	return b.cfg.Accounts.ask(confirmation{op: "lock", code: p.ID, name: p.Label(), reason: reason, admin: r.User}, "Lock", true, lines...)
}

// lockWindow is the window that locks printers: a box for each printer that
// is not locked, and the locked ones listed. A refusal is a window too.
func (b *Bot) lockWindow(ctx context.Context, r Request) Modal {
	if refusal, ok := b.mayLock(ctx, r.User); !ok {
		return window(lockTitle, refusal.Lines...)
	}

	printers, refusal, ok := b.named(ctx, nil)
	if !ok {
		return window(lockTitle, refusal.Lines...)
	}

	locks := b.cfg.Accounts.Locks()

	var (
		free   []Printer
		locked []Field
	)

	for _, p := range printers {
		if l, ok := locks[p.ID]; ok && l.holds() {
			locked = append(locked, Field{Label: p.Label(), Value: lockedLine(l, b.cfg.Now())})
		} else {
			free = append(free, p)
		}
	}

	if len(free) == 0 {
		m := window(lockTitle, "Every printer is locked. "+SlashCommand+" unlock lets members use one again.")
		m.Fields = locked

		return m
	}

	m := window(lockTitle, "Choose the printers to lock.", lockMeans)
	if len(locked) > 0 {
		m.Lines, m.Fields = append(m.Lines, "Locked now:"), locked
	}

	m.Inputs = []Input{
		printerBoxes("Printers to lock", free),
		{ID: "reason", Label: "Reason", Optional: true,
			Hint: "Such as the class, or the maintenance being done. It is posted in #bots with the lock."},
	}
	m.Callback, m.Submit = lockPick, "Lock"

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

// lockConfirmed locks the printer an admin was asked about.
func (b *Bot) lockConfirmed(ctx context.Context, admin string, c confirmation) Message {
	return say(b.lockOne(ctx, admin, Printer{ID: c.code, Name: c.name}, c.reason))
}

// lockPicked locks the printers ticked in the window.
func (b *Bot) lockPicked(ctx context.Context, it Interaction, _ UI) Modal {
	printers, err := b.printers(ctx)
	if err != nil {
		return window(lockTitle, cannotRead)
	}

	reason := strings.Join(strings.Fields(it.Inputs["reason"]), " ")

	var lines []string
	for _, p := range ticked(printers, it) {
		lines = append(lines, b.lockOne(ctx, it.User, p, reason))
	}

	if len(lines) == 0 {
		lines = []string{"Those printers are gone. Run " + SlashCommand + " lock again."}
	}

	return window(lockTitle, lines...)
}

// lockOne locks a printer, and tells #bots so members know why it left their
// printer list. It answers what to tell the admin.
func (b *Bot) lockOne(ctx context.Context, admin string, p Printer, reason string) string {
	answer, locked := b.cfg.Accounts.lockPrinter(ctx, admin, p.ID, p.Label(), reason)
	if !locked {
		return answer
	}

	line := "🔒 " + p.Label() + " is locked"
	if reason != "" {
		line += ": " + reason
	}

	b.announce(ctx, admin, "Locked by", line+". Only admins can use it on the printer server until it is unlocked.")

	return answer
}

// unlock asks to unlock one printer, or opens the window to tick several.
func (b *Bot) unlock(ctx context.Context, r Request, args []string, ui UI) Message {
	if len(args) == 0 && openPicker(ctx, ui, unlockTitle, "Reading the locks…", func() Modal { return b.unlockWindow(ctx, r) }) {
		return Message{}
	}

	if refusal, ok := b.mayLock(ctx, r.User); !ok {
		return refusal
	}

	locks := b.cfg.Accounts.Locks()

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

	return b.cfg.Accounts.ask(confirmation{op: "unlock", code: p.ID, name: p.Label(), admin: r.User}, "Unlock", false,
		"Unlock "+p.Label()+"? Members can use it again at once.")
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
func (b *Bot) unlockWindow(ctx context.Context, r Request) Modal {
	if refusal, ok := b.mayLock(ctx, r.User); !ok {
		return window(unlockTitle, refusal.Lines...)
	}

	locks := b.cfg.Accounts.Locks()
	if len(locks) == 0 {
		return window(unlockTitle, "No printer is locked.")
	}

	boxes := printerBoxes("Locked printers", b.lockedPrinters(ctx, locks))
	for i, c := range boxes.Choices {
		boxes.Choices[i].Detail = lockedLine(locks[c.Value], b.cfg.Now())
	}

	m := window(unlockTitle, "Choose the printers members may use again.")
	m.Inputs, m.Callback, m.Submit = []Input{boxes}, unlockPick, "Unlock"

	return m
}

// unlockConfirmed unlocks the printer an admin was asked about.
func (b *Bot) unlockConfirmed(ctx context.Context, admin string, c confirmation) Message {
	return say(b.unlockOne(ctx, admin, Printer{ID: c.code, Name: c.name}))
}

// unlockPicked unlocks the printers ticked in the window.
func (b *Bot) unlockPicked(ctx context.Context, it Interaction, _ UI) Modal {
	var lines []string
	for _, p := range ticked(b.lockedPrinters(ctx, b.cfg.Accounts.Locks()), it) {
		lines = append(lines, b.unlockOne(ctx, it.User, p))
	}

	if len(lines) == 0 {
		lines = []string{"Those printers are not locked any more."}
	}

	return window(unlockTitle, lines...)
}

// unlockOne unlocks a printer, and tells #bots who may use it again: every
// member, or those with the authorization a rule asks for. It answers what to
// tell the admin.
func (b *Bot) unlockOne(ctx context.Context, admin string, p Printer) string {
	answer, was := b.cfg.Accounts.unlockPrinter(ctx, admin, p.ID)
	if !was {
		return answer
	}

	who := "Members"
	if needs := b.cfg.Accounts.NeedsOf(p.ID); needs != "" {
		who = "Members with " + needs
	}

	b.announce(ctx, admin, "Unlocked by", "🔓 "+p.Label()+" is unlocked. "+who+" can use it again.")

	return answer
}

// announce posts a lock or an unlock in #bots, with the admin's name.
func (b *Bot) announce(ctx context.Context, admin, did, line string) {
	if b.cfg.Chat == nil || b.cfg.StatusChannel == "" {
		return
	}

	m := Message{Lines: []string{line}, Byline: &Byline{Text: did, Who: Person{Chat: admin}}}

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
