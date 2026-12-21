package domain

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// This file is locking printers (docs/design.md, "Locking printers"). An admin
// locks a printer for a class or for maintenance, and from then on only admins
// can use it on the printer server.
//
// The server has no lock of its own, and no group the bot could deny at once.
// What it has is a block: one grant, written on one printer for one account,
// that removes everything that account's role gives it there. So a lock is a
// block for every account that could use the printer, written by the bot's
// admin account. The blocks themselves are kept per printer in blocks.go,
// shared with printers that need another authorization (0.15.0). The bot
// remembers which blocks it wrote, and unlock withdraws those that no rule
// still wants, so a block an admin wrote by hand outlives any lock.
//
// A lock is kept in step with the accounts: an account made while the printer
// is locked is blocked too, and one made an admin is let through. That runs
// after each account change the bot makes, and every few minutes for changes
// made by hand. A block an admin lifts by hand on the server stays lifted until
// the unlock: that is how one person, such as a class's teacher, keeps a
// locked printer.

// Blocks is the server's deny on single printers, written as the bot's admin
// account. internal/serverhttp implements it.
type Blocks interface {
	// Blocked are the accounts, by id, that a block on the printer names.
	Blocked(ctx context.Context, printer string) ([]string, error)
	// Block writes a block on the printer for the account, and answers
	// whether the server did not already hold it. It refuses an account that
	// holds admin, and the bot's own, with ErrAdminAccount.
	Block(ctx context.Context, printer string, a Account) (bool, error)
	// Unblock withdraws it. One that is not there is not an error.
	Unblock(ctx context.Context, printer, id string) error
}

// Lock is one printer an admin locked, kept by the printer's id.
type Lock struct {
	// Name is the printer's name when it was locked.
	Name string `json:"name"`
	// By is the admin's chat user, and ByName their name there.
	By     string    `json:"by"`
	ByName string    `json:"by_name,omitempty"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at"`
	// Allowed are accounts whose block the bot wrote and an admin lifted by
	// hand on the server while the printer was locked. The bot leaves them
	// able to use the printer until it is unlocked.
	Allowed map[string]string `json:"allowed,omitempty"`
	// Lifting is an unlock begun: the bot withdraws the blocks only the lock
	// wanted, and the record goes once that is done.
	Lifting bool `json:"lifting,omitempty"`
	// Blocked and Writing are where 0.13.0 and 0.14.0 kept a lock's blocks.
	// They move to MembersState.Blocks when the state is read, and are not
	// written again.
	Blocked map[string]string `json:"blocked,omitempty"`
	Writing map[string]string `json:"writing,omitempty"`
}

// The lock's timing.
const (
	// lockFirst is the first look after a start, which finishes a lock or an
	// unlock a crash cut short, and lockTick the next ones.
	lockFirst = time.Minute
	lockTick  = 5 * time.Minute
	// lockWait bounds the blocks of one lock or unlock: one call per account,
	// some seconds on a Raspberry Pi for a few hundred.
	lockWait = 2 * time.Minute
)

// errLocksOff is a service built without Blocks.
var errLocksOff = errors.New("locking is off: the bot has no sign-in to the printer server")

// LocksOn is whether the bot can lock printers.
func (s *AccountsService) LocksOn() bool { return s.cfg.Blocks != nil }

// LockOf is the lock on a printer, if any. It reads a copy, so a status answer
// never waits for a lock being written.
func (s *AccountsService) LockOf(printer string) (Lock, bool) {
	s.pending.Lock()
	defer s.pending.Unlock()

	l, ok := s.locks[printer]

	return l, ok
}

// Locks are every lock, by printer id, as a copy.
func (s *AccountsService) Locks() map[string]Lock {
	s.pending.Lock()
	defer s.pending.Unlock()

	return maps.Clone(s.locks)
}

// publishLocks copies the locks for LockOf and Locks. It runs at every save,
// with the writer's lock held.
func (s *AccountsService) publishLocks() {
	view := make(map[string]Lock, len(s.st.Locks))
	for id, l := range s.st.Locks {
		view[id] = Lock{Name: l.Name, By: l.By, ByName: l.ByName, Reason: l.Reason, At: l.At, Lifting: l.Lifting}
	}

	s.pending.Lock()
	s.locks = view
	s.pending.Unlock()
}

// trustedAccounts reads the account list, which must hold the bot's own
// account. A list that does not would lift every block at once.
func (s *AccountsService) trustedAccounts(ctx context.Context) ([]Account, error) {
	accounts, err := s.cfg.Accounts.List(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the port's own error.
	}

	if !slices.ContainsFunc(accounts, func(a Account) bool { return strings.EqualFold(a.Username, s.cfg.BotAccount) }) {
		return nil, errors.New("the account list does not hold the bot's own account, so it cannot be trusted")
	}

	return accounts, nil
}

// lockable are the accounts a lock blocks, by id: every account the bot looks
// after, in any state, and every other account that could print. Never an
// admin and never the bot's own. A viewer the bot does not look after, such as
// a display's, cannot print and is left alone.
func (s *AccountsService) lockable(accounts []Account) map[string]Account {
	members := map[string]bool{}
	for _, rec := range s.st.Members {
		members[rec.AccountID] = true
	}

	out := map[string]Account{}

	for _, a := range accounts {
		if a.Role == RoleAdmin || strings.EqualFold(a.Username, s.cfg.BotAccount) {
			continue
		}

		if members[a.ID] || a.Role != RoleViewer {
			out[a.ID] = a
		}
	}

	return out
}

// lockPrinter locks a printer for an admin who confirmed it. It answers what
// it did, and whether the printer is locked now and was not before.
func (s *AccountsService) lockPrinter(ctx context.Context, admin, printer, name, reason string) (string, bool) {
	if s.cfg.Blocks == nil {
		return capitalize(errLocksOff.Error()) + ".", false
	}

	byName := admin
	if s.cfg.Directory != nil {
		if n, err := s.cfg.Directory.Name(ctx, admin); err == nil && n != "" {
			byName = n
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.cfg.Now()

	l := s.st.Locks[printer]
	if l != nil && !l.Lifting {
		return name + " is locked already, " + lockedLine(*l, now) + ".", false
	}

	// In step under the reason that holds now first, so a block an admin
	// lifted by hand is kept for that reason and not taken for the lock's.
	accounts, err := s.trustedAccounts(ctx)
	if s.st.Blocks[printer] != nil {
		_ = s.syncPrinter(ctx, printer, accounts, err == nil) // what fails here, the lock's own call does again
	}

	switch {
	case l != nil:
		// An unlock that has not finished: lock it again, keeping the blocks.
		l.Lifting, l.Name, l.By, l.ByName, l.Reason, l.At = false, name, admin, byName, reason, now
		l.Allowed = nil
	default:
		l = &Lock{Name: name, By: admin, ByName: byName, Reason: reason, At: now}
		s.st.Locks[printer] = l
	}

	s.ledger(printer).Name = name
	s.save() // the record first: what this call cannot block, the next look does

	if err == nil {
		err = s.syncPrinter(ctx, printer, accounts, true)
	}

	blocked := len(s.blocksOn(printer))
	s.tidy(printer)
	s.save()
	s.log.Info("printer locked", "by", admin, "printer", name, "id", printer, "reason", reason,
		"blocked", blocked, "error", err)

	if err != nil {
		return name + " is locked, but the bot could not block every account on it yet (" + count(blocked, "account") +
			" blocked so far). It tries again every few minutes.", true
	}

	return name + " is locked. Only admins can use it on the printer server now; " +
		count(blocked, "account") + " blocked.", true
}

// unlockPrinter unlocks a printer for an admin who confirmed it. It answers
// what it did, and whether the printer was locked.
func (s *AccountsService) unlockPrinter(ctx context.Context, admin, printer string) (string, bool) {
	if s.cfg.Blocks == nil {
		return capitalize(errLocksOff.Error()) + ".", false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	l := s.st.Locks[printer]
	if l == nil {
		return "That printer is not locked.", false
	}

	name := l.Name

	// In step under the lock first, so a block an admin lifted by hand during
	// it is the lock's exception, which ends now, and not the rule's.
	// A printer a rule names keeps the rule's blocks, which need the accounts.
	accounts, err := s.trustedAccounts(ctx)
	trusted := err == nil

	if !l.Lifting {
		_ = s.syncPrinter(ctx, printer, accounts, trusted) // what fails here, the next call does again
	}

	l.Lifting = true
	s.save() // the record first: what this call cannot lift, the next look does

	err = s.syncPrinter(ctx, printer, accounts, trusted)
	if err == nil {
		delete(s.st.Locks, printer)
	}

	left := len(s.blocksOn(printer))
	s.tidy(printer)
	s.save()
	s.log.Info("printer unlocked", "by", admin, "printer", name, "id", printer, "still_blocked", left, "error", err)

	switch {
	case errors.Is(err, errWaiting):
		return name + " is being unlocked. Its rule waits for the bot to read every member's page, a few minutes after a start; " +
			"the unlock finishes then.", true
	case err != nil:
		return name + " is being unlocked, but the bot could not lift every block yet. It tries again every few minutes.", true
	}

	if need := s.ruleNeeds(printer); need != "" {
		return name + " is unlocked. Members with " + need + " can use it again.", true
	}

	return name + " is unlocked. Members can use it again.", true
}

// ruleNeeds is the authorization the rule pinned to a printer needs, while the
// bot blocks for it, with the writer's lock held.
func (s *AccountsService) ruleNeeds(printer string) string {
	if pb := s.st.Blocks[printer]; pb != nil && pb.Rule != nil && s.enforced(pb.Rule.Authorization) {
		return pb.Rule.Authorization
	}

	return ""
}

// lockedLine says who locked a printer, when and why.
func lockedLine(l Lock, now time.Time) string {
	who := l.ByName
	if who == "" {
		who = "an admin"
	}

	line := "by " + who + " " + clock(l.At, now)
	if l.Reason != "" {
		line += ": " + l.Reason
	}

	if l.Lifting {
		line += " (being unlocked)"
	}

	return line
}

// count is a number and a noun, such as "1 account" or "3 accounts".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}

	return fmt.Sprintf("%d %ss", n, noun)
}
