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
// admin account. The bot remembers which blocks it wrote, and unlock withdraws
// those and no others, so a block an admin wrote by hand outlives any lock.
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
	// Blocked are the accounts the bot wrote a block for, by id, with their
	// usernames. Unlock withdraws these and no others.
	Blocked map[string]string `json:"blocked,omitempty"`
	// Writing are blocks about to be written. After a crash, the ones the
	// server holds are the bot's.
	Writing map[string]string `json:"writing,omitempty"`
	// Allowed are accounts whose block the bot wrote and an admin lifted by
	// hand on the server. The bot leaves them able to use the printer until
	// it is unlocked.
	Allowed map[string]string `json:"allowed,omitempty"`
	// Lifting is an unlock begun: the bot withdraws its blocks, and the
	// record goes once none is left.
	Lifting bool `json:"lifting,omitempty"`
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

	switch {
	case l != nil && !l.Lifting:
		return name + " is locked already, " + lockedLine(*l, now) + ".", false
	case l != nil:
		// An unlock that has not finished: lock it again, keeping the blocks.
		l.Lifting, l.Name, l.By, l.ByName, l.Reason, l.At = false, name, admin, byName, reason, now
		l.Allowed = nil
	default:
		l = &Lock{Name: name, By: admin, ByName: byName, Reason: reason, At: now}
		s.st.Locks[printer] = l
	}

	s.save() // the record first: what this call cannot block, the next look does

	accounts, err := s.trustedAccounts(ctx)
	if err == nil {
		err = s.syncLock(ctx, printer, l, accounts)
	}

	s.save()
	s.log.Info("printer locked", "by", admin, "printer", name, "id", printer, "reason", reason,
		"blocked", len(l.Blocked), "error", err)

	if err != nil {
		return name + " is locked, but the bot could not block every account on it yet (" + count(len(l.Blocked), "account") +
			" blocked so far). It tries again every few minutes.", true
	}

	return name + " is locked. Only admins can use it on the printer server now; " +
		count(len(l.Blocked), "account") + " blocked.", true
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
	l.Lifting = true
	s.save() // the record first: what this call cannot lift, the next look does

	err := s.syncLock(ctx, printer, l, nil)
	if err == nil && len(l.Blocked) == 0 && len(l.Writing) == 0 {
		delete(s.st.Locks, printer)
	}

	s.save()
	s.log.Info("printer unlocked", "by", admin, "printer", name, "id", printer, "left", len(l.Blocked), "error", err)

	if err != nil {
		return name + " is being unlocked, but the bot could not lift every block yet (" + count(len(l.Blocked), "account") +
			" still blocked). It tries again every few minutes.", true
	}

	return name + " is unlocked. Members can use it again.", true
}

// syncLock brings one lock in step with the server and the accounts. An
// unlock withdraws every block the bot wrote; a lock blocks each account in
// lockable that the server does not already block. It answers the last call
// that failed, and the next look tries it again.
func (s *AccountsService) syncLock(ctx context.Context, printer string, l *Lock, accounts []Account) error {
	held, err := s.cfg.Blocks.Blocked(ctx, printer)
	if err != nil {
		return err //nolint:wrapcheck // the port's own error.
	}

	onServer := map[string]bool{}
	for _, id := range held {
		onServer[id] = true
	}

	if l.Blocked == nil {
		l.Blocked = map[string]string{}
	}

	if l.Allowed == nil {
		l.Allowed = map[string]string{}
	}

	// Blocks a crash cut short: the ones the server holds are the bot's.
	for id, username := range l.Writing {
		if onServer[id] {
			l.Blocked[id] = username
		}
	}

	l.Writing = nil

	var want map[string]Account
	if !l.Lifting {
		want = s.lockable(accounts)
	}

	failed := s.keepOwnBlocks(ctx, printer, l, want, onServer)

	if l.Lifting {
		return failed
	}

	for id := range l.Allowed {
		if find(accounts, id) == nil {
			delete(l.Allowed, id) // the account is gone
		}
	}

	var write []Account

	for _, id := range slices.Sorted(maps.Keys(want)) {
		if !onServer[id] && l.Blocked[id] == "" && l.Allowed[id] == "" {
			write = append(write, want[id])
		}
	}

	if len(write) == 0 {
		return failed
	}

	l.Writing = map[string]string{}
	for _, a := range write {
		l.Writing[a.ID] = a.Username
	}

	s.save()

	for _, a := range write {
		wrote, err := s.cfg.Blocks.Block(ctx, printer, a)

		switch {
		case err != nil:
			failed = err
		case wrote:
			l.Blocked[a.ID] = a.Username
		}
	}

	l.Writing = nil

	return failed
}

// keepOwnBlocks goes through the blocks the bot wrote: it withdraws the ones
// no longer wanted (an unlock, an account made an admin or deleted), and takes
// in the ones an admin lifted by hand. A wanted block that is gone is a lift
// by hand only when some of the bot's blocks are still there: all gone at
// once is a server that lost them, such as one restored from a backup, and
// they are written again.
func (s *AccountsService) keepOwnBlocks(
	ctx context.Context, printer string, l *Lock, want map[string]Account, onServer map[string]bool,
) error {
	lost := !l.Lifting && len(l.Blocked) > 1 && !slices.ContainsFunc(slices.Collect(maps.Keys(l.Blocked)),
		func(id string) bool { return onServer[id] })

	var failed error

	for _, id := range slices.Sorted(maps.Keys(l.Blocked)) {
		a, wanted := want[id]

		switch {
		case wanted && onServer[id]:
			l.Blocked[id] = a.Username // a username may change
		case wanted && lost:
			delete(l.Blocked, id) // written again below
		case wanted:
			s.log.Info("lock: an admin lifted a block on the server by hand; the account keeps the printer until it is unlocked",
				"printer", l.Name, "account", l.Blocked[id])
			l.Allowed[id] = l.Blocked[id]
			delete(l.Blocked, id)
		case !onServer[id]:
			delete(l.Blocked, id) // gone already
		default:
			if err := s.cfg.Blocks.Unblock(ctx, printer, id); err != nil {
				failed = err

				continue
			}

			delete(l.Blocked, id)
		}
	}

	if lost {
		s.log.Warn("lock: every block the bot wrote on the printer is gone from the server; writing them again",
			"printer", l.Name)
	}

	return failed
}

// keepLocks brings every lock in step, with the writer's lock held. It runs
// after each account change the bot makes, and every lockTick.
func (s *AccountsService) keepLocks(ctx context.Context) {
	if len(s.st.Locks) == 0 || s.cfg.Blocks == nil {
		return
	}

	accounts, err := s.trustedAccounts(ctx)
	if err != nil {
		s.log.Warn("lock: cannot read the accounts; the locks are kept in step at the next look", "error", err)

		return
	}

	for _, printer := range slices.Sorted(maps.Keys(s.st.Locks)) {
		l := s.st.Locks[printer]

		before := len(l.Blocked)
		if err := s.syncLock(ctx, printer, l, accounts); err != nil {
			s.log.Warn("lock: could not keep a lock in step; the next look tries again", "printer", l.Name, "error", err)
		} else if l.Lifting && len(l.Blocked) == 0 {
			delete(s.st.Locks, printer)
			s.log.Info("lock: an unlock cut short was finished", "printer", l.Name)

			continue
		}

		if after := len(l.Blocked); after != before {
			s.log.Info("lock: kept in step with the accounts", "printer", l.Name, "blocked", after, "was", before)
		}
	}

	s.save()
}

// KeepLocks brings every lock in step now.
func (s *AccountsService) KeepLocks(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.keepLocks(ctx)
}

// RunLocks keeps the locks in step until ctx ends.
func (s *AccountsService) RunLocks(ctx context.Context) {
	if s.cfg.Blocks == nil {
		return
	}

	timer := time.NewTimer(lockFirst)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		s.KeepLocks(ctx)
		timer.Reset(lockTick)
	}
}

// ownBlocks are the blocks the bot wrote for locks, by account id, as the
// sweep's report of hand-written grants spells them.
func (s *AccountsService) ownBlocks() map[string]map[string]bool {
	out := map[string]map[string]bool{}

	for printer, l := range s.st.Locks {
		for id := range l.Blocked {
			if out[id] == nil {
				out[id] = map[string]bool{}
			}

			out[id]["blocked on device:"+printer] = true
		}
	}

	return out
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
