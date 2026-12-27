package domain

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

// This file is the blocks the bot writes on single printers (docs/design.md,
// "Locking printers" and "Printers that need another authorization"). A block
// is the server's only deny on one printer, and the bot writes one for two
// reasons: an admin's lock, and a printer_authorizations rule that a printer
// needs an authorization the account's member does not hold. Both write the
// same tuple, so the bot keeps one record per printer of the blocks it wrote,
// whatever the reason, and works out from the lock and the rule which blocks
// the printer wants now.
//
//   - Locked: every account lockable names.
//   - Not locked, and a rule names it: every lockable account but the members
//     who hold the authorization.
//   - Neither: none. The bot withdraws the blocks it wrote.
//
// There are no exceptions: a block the printer wants and the server does not
// hold is written, whoever lifted it. The bot withdraws only blocks it wrote,
// so a block written by hand outlives any lock and any rule.

// PrinterBlocks are the blocks the bot wrote on one printer, and the rule
// pinned to it.
type PrinterBlocks struct {
	// Name is the printer's name when the bot last saw it.
	Name string `json:"name,omitempty"`
	// Blocked are the accounts the bot blocks, by id, with their usernames.
	// The bot withdraws these and no others. An account is recorded before its
	// block is written, so a crash or a failed call leaves no block on the
	// server that the bot does not know for its own.
	Blocked map[string]string `json:"blocked,omitempty"`
	// Rule is the printer_authorizations rule pinned to this printer. A rule
	// that names a printer by name stays pinned to its id, so a rename on the
	// server lifts no block.
	Rule *PrinterRule `json:"rule,omitempty"`
	// Gone is a printer the fleet no longer lists to the bot. On beta.4 that
	// is a printer retired, which keeps its grants, or one the module may no
	// longer see. The bot leaves its blocks as they are until it is back.
	Gone bool `json:"gone,omitempty"`
}

// BlockStatus is the blocks the bot wrote on one printer, for the bot
// command.
type BlockStatus struct {
	PrinterID string
	Name      string
	Blocked   int
	Locked    bool
	// Authorization is the rule pinned to the printer, if any.
	Authorization string
	Gone          bool
}

// PrinterLister lists the fleet. Fleet satisfies it.
type PrinterLister interface {
	Printers(ctx context.Context) ([]Printer, error)
}

// RuleStatus is one printer_authorizations rule as the bot applies it, for
// the bot command.
type RuleStatus struct {
	// Printer and Authorization are the rule as the setting writes it.
	Printer       string
	Authorization string
	// PrinterID is the printer the rule is pinned to, and PrinterName its
	// name then. Empty while no printer on the server matches.
	PrinterID   string
	PrinterName string
	// Holders are the members who hold the authorization, and Blocked the
	// accounts the bot blocks on the printer.
	Holders int
	Blocked int
	// Enforced is whether the bot blocks for the rule yet: once a full sweep
	// has read every member's page for its authorization.
	Enforced bool
	// Gone is a pinned printer the fleet no longer lists to the bot.
	Gone bool
}

var (
	// errUntrusted is an account list the bot could not read or trust, when
	// the blocks a printer wants depend on it.
	errUntrusted = errors.New("the account list cannot be read or trusted, so the blocks are left as they are")
	// errWaiting is an unlock of a printer whose rule waits for the sweep to
	// read every member's page: which blocks the rule wants is not known yet.
	errWaiting = errors.New("the printer's rule waits for the sweep to read every member's page")
)

// The rules' timing. A lock is kept in step every lockTick; a printer with a
// rule alone once a ruleTick, and after each change the bot makes. Nobody
// loses an authorization but by the sweep, which runs about as often.
const ruleTick = 24 * time.Hour

// holdBreakerMin is the fewest holders who must all lose an authorization in
// one full pass before that is taken for a renamed authorization rather than
// believed. Losing one is rare, so two at once is already suspect.
const holdBreakerMin = 2

// ledger is a printer's record of blocks, made when it has none.
func (s *AccountsService) ledger(printer string) *PrinterBlocks {
	pb := s.st.Blocks[printer]
	if pb == nil {
		pb = &PrinterBlocks{}
		s.st.Blocks[printer] = pb
	}

	if pb.Blocked == nil {
		pb.Blocked = map[string]string{}
	}

	return pb
}

// blocksOn are the blocks the bot wrote on a printer.
func (s *AccountsService) blocksOn(printer string) map[string]string {
	if pb := s.st.Blocks[printer]; pb != nil {
		return pb.Blocked
	}

	return nil
}

// tidy drops a printer's record once it holds nothing.
func (s *AccountsService) tidy(printer string) {
	pb := s.st.Blocks[printer]
	if pb != nil && len(pb.Blocked) == 0 && pb.Rule == nil {
		delete(s.st.Blocks, printer)
	}
}

// enforced is whether the bot blocks for an authorization yet: once a full
// sweep has read every member's page for it, so that its holders are known
// before anyone is blocked. With the sweep off, at once.
func (s *AccountsService) enforced(authorization string) bool {
	if s.cfg.Sweep.Interval <= 0 {
		return true
	}

	return slices.ContainsFunc(s.st.Sweep.Recorded, func(a string) bool { return strings.EqualFold(a, authorization) })
}

// unrecorded is whether a rule names an authorization no full sweep has read
// every member's page for yet. The next look of the sweep is a full pass.
func (s *AccountsService) unrecorded() bool {
	for _, name := range s.cfg.PrinterRules.Authorizations() {
		if !slices.ContainsFunc(s.st.Sweep.Recorded, func(a string) bool { return strings.EqualFold(a, name) }) {
			return true
		}
	}

	return false
}

// bindRules pins each rule to the printer it names, with the writer's lock
// held. A rule names a printer's id, or its name. A name, once matched, stays
// pinned to that printer's id while the printer is on the server, so a rename
// lifts no block. A pin whose rule is gone is dropped. A printer the fleet no
// longer lists is marked gone and left as it is. Without the fleet nothing
// changes, not even the pin of a rule whose name was edited, until the
// printers can be read.
func (s *AccountsService) bindRules(ctx context.Context) {
	pins := map[string]string{} // a rule's printer, in lower case → printer id
	for id, pb := range s.st.Blocks {
		if pb.Rule != nil {
			pins[strings.ToLower(pb.Rule.Printer)] = id
		}
	}

	rules := s.cfg.PrinterRules
	if len(rules) == 0 && len(pins) == 0 {
		return
	}

	var printers []Printer

	if len(rules) > 0 {
		var err error

		printers, err = s.readFleet(ctx)
		if err != nil {
			s.log.Warn("printer authorization: cannot read the printers; the rules stay pinned as they are", "error", err)

			return
		}
	}

	byID := make(map[string]Printer, len(printers))
	for _, p := range printers {
		byID[p.ID] = p
	}

	bound := map[string]PrinterRule{}

	for _, r := range rules {
		id := s.match(r, pins[strings.ToLower(r.Printer)], printers, byID)
		if id == "" {
			s.unmatchedRule(r, printers)

			continue
		}

		delete(s.unmatched, strings.ToLower(r.Printer))

		if other, taken := bound[id]; taken {
			s.log.Warn("printer authorization: two rules name one printer; the first is kept", "rule", r.Printer, "kept", other.Printer)

			continue
		}

		bound[id] = r
	}

	for id, pb := range s.st.Blocks {
		r, ok := bound[id]

		switch {
		case ok && (pb.Rule == nil || *pb.Rule != r):
			s.log.Info("printer authorization: a rule is pinned to the printer",
				"printer", byID[id].Label(), "id", id, "authorization", r.Authorization)

			pb.Rule = &r
		case !ok && pb.Rule != nil:
			s.log.Info("printer authorization: no rule names the printer any more; the bot lifts its blocks for it",
				"printer", pb.Name, "id", id, "authorization", pb.Rule.Authorization)

			pb.Rule = nil
		}

		if len(printers) == 0 {
			continue
		}

		p, here := byID[id]

		switch {
		case here:
			if pb.Gone {
				s.log.Info("blocks: the printer is on the server again", "printer", p.Label(), "id", id)
			}

			pb.Name, pb.Gone = p.Label(), false
		case !pb.Gone:
			s.log.Warn("blocks: the printer is not on the server's list for the bot any more; its blocks are left as they are",
				"printer", pb.Name, "id", id, "blocks", len(pb.Blocked))

			pb.Gone = true
		}
	}

	for id, r := range bound {
		if s.st.Blocks[id] == nil {
			s.st.Blocks[id] = &PrinterBlocks{Name: byID[id].Label(), Rule: &r}
			s.log.Info("printer authorization: a rule is pinned to the printer",
				"printer", byID[id].Label(), "id", id, "authorization", r.Authorization)
		}
	}
}

// readFleet lists the printers. A fleet that lists none is not believed: it
// would unpin every rule.
func (s *AccountsService) readFleet(ctx context.Context) ([]Printer, error) {
	if s.cfg.Fleet == nil {
		return nil, errors.New("the bot has no fleet to read")
	}

	fctx, cancel := context.WithTimeout(ctx, fleetTimeout)
	defer cancel()

	printers, err := s.cfg.Fleet.Printers(fctx)

	switch {
	case err != nil:
		return nil, err
	case len(printers) == 0:
		return nil, errors.New("the fleet lists no printer")
	}

	return printers, nil
}

// match is the printer a rule names: an id, then the printer its name is
// pinned to while that printer is on the server, then a printer of that name.
// A pinned printer gone from the fleet keeps its pin unless another printer
// now has the name, as a printer registered again under a new id would.
func (s *AccountsService) match(r PrinterRule, pinned string, printers []Printer, byID map[string]Printer) string {
	if byID[r.Printer].ID != "" {
		return r.Printer
	}

	if pinned != "" && byID[pinned].ID != "" {
		return pinned
	}

	for _, p := range printers {
		if p.Name != "" && strings.EqualFold(p.Name, r.Printer) {
			return p.ID
		}
	}

	return pinned
}

// unmatchedRule warns, once a start and again when the printers' names
// change, about a rule no printer on the server matches: until one does, the
// rule blocks nobody.
func (s *AccountsService) unmatchedRule(r PrinterRule, printers []Printer) {
	names := make([]string, 0, len(printers))
	for _, p := range printers {
		names = append(names, p.Label())
	}

	slices.Sort(names)

	key, seen := strings.ToLower(r.Printer), strings.Join(names, "\x00")
	if s.unmatched[key] == seen {
		return
	}

	s.unmatched[key] = seen
	s.log.Warn("printer authorization: no printer on the server matches a rule, so it blocks nobody yet",
		"rule", r.Printer, "authorization", r.Authorization, "similar", strings.Join(similar(r.Printer, printers), ", "))
}

// similar are the names of the printers that share a word of two letters or
// more with a rule's printer, for a rule that matches none.
func similar(rule string, printers []Printer) []string {
	var out []string

	for _, p := range printers {
		name := strings.ToLower(p.Label())

		for _, word := range strings.Fields(strings.ToLower(rule)) {
			if len(word) >= 2 && slices.Contains(strings.Fields(name), word) {
				out = append(out, p.Label())

				break
			}
		}
	}

	return out
}

// wanted are the accounts a printer wants blocked now, by id.
func (s *AccountsService) wanted(pb *PrinterBlocks, l *Lock, accounts []Account) map[string]Account {
	switch {
	case l.holds():
		return s.lockable(accounts)
	case pb.Rule != nil && s.enforced(pb.Rule.Authorization):
		want := s.lockable(accounts)

		for _, rec := range s.st.Members {
			if _, h := holdOf(rec, pb.Rule.Authorization); h != nil {
				delete(want, rec.AccountID)
			}
		}

		return want
	}

	return nil
}

// frozen is a printer whose rule waits for the sweep to read every member's
// page, and no lock holds it: its blocks stay as they are, neither written
// nor lifted, so a renamed authorization or a sweep turned on opens nothing.
func (s *AccountsService) frozen(pb *PrinterBlocks, l *Lock) bool {
	return pb != nil && pb.Rule != nil && !s.enforced(pb.Rule.Authorization) && !l.holds()
}

// syncPrinter brings one printer's blocks in step with its lock, its rule and
// the accounts. trusted says whether accounts is a list the bot may act on;
// without one, only a printer that wants no block is changed. It answers the
// last call that failed, and the next look tries it again.
func (s *AccountsService) syncPrinter(ctx context.Context, printer string, accounts []Account, trusted bool) error {
	pb := s.ledger(printer)
	l := s.st.Locks[printer]

	if s.frozen(pb, l) {
		if l != nil {
			return errWaiting // an unlock waits until the rule's blocks are known
		}

		return nil
	}

	if !trusted && (l.holds() || pb.Rule != nil) {
		return errUntrusted
	}

	held, err := s.cfg.Blocks.Blocked(ctx, printer)
	if err != nil {
		return err
	}

	onServer := map[string]bool{}
	for _, id := range held {
		onServer[id] = true
	}

	want := s.wanted(pb, l, accounts)

	var failed error

	for _, id := range slices.Sorted(maps.Keys(pb.Blocked)) {
		if _, wanted := want[id]; wanted {
			continue
		}

		if onServer[id] {
			if err := s.cfg.Blocks.Unblock(ctx, printer, id); err != nil {
				failed = err

				continue
			}
		}

		delete(pb.Blocked, id)
	}

	var write []Account

	again := 0 // blocks the bot wrote before, and the server lost or an admin lifted

	for _, id := range slices.Sorted(maps.Keys(want)) {
		ours := pb.Blocked[id] != ""

		switch {
		case !onServer[id]:
			write = append(write, want[id])

			if ours {
				again++
			}
		case !ours:
			continue // written by hand: not the bot's to withdraw
		}

		pb.Blocked[id] = want[id].Username // a username may change
	}

	if len(write) == 0 {
		return failed
	}

	if again > 0 {
		s.log.Info("blocks: some blocks the bot wrote were gone from the server; writing them again",
			"printer", pb.Name, "blocks", again)
	}

	s.save() // the record first

	for _, a := range write {
		wrote, err := s.cfg.Blocks.Block(ctx, printer, a)

		switch {
		case err != nil:
			failed = err // it may have reached the server all the same, so it stays recorded
		case !wrote:
			delete(pb.Blocked, a.ID) // written by hand since the bot looked
		}
	}

	return failed
}

// keptPrinters are the printers with a lock or a record of blocks, sorted.
func (s *AccountsService) keptPrinters() []string {
	ids := slices.Collect(maps.Keys(s.st.Blocks))
	for id := range s.st.Locks {
		if s.st.Blocks[id] == nil {
			ids = append(ids, id)
		}
	}

	slices.Sort(ids)

	return ids
}

// keepBlocks brings every printer's blocks in step, with the writer's lock
// held: the rules are pinned again, and each printer with a lock or a record
// of blocks is kept in step. It runs after each account change the bot makes,
// after a check gives a member an authorization, after a sweep, a minute after
// a start, and once a ruleTick.
func (s *AccountsService) keepBlocks(ctx context.Context) { s.keep(ctx, true) }

// keep brings the blocks in step: every printer when all is set, otherwise
// the locked printers alone, which is what the lockTick does. It reads the
// account list only when a printer needs it, and it stops after lockWait, so
// a server that hangs keeps the writer's lock for no longer.
func (s *AccountsService) keep(ctx context.Context, all bool) {
	switch {
	case s.cfg.Blocks == nil:
		return
	case !all && len(s.st.Locks) == 0:
		return
	case len(s.st.Locks) == 0 && len(s.st.Blocks) == 0 && len(s.cfg.PrinterRules) == 0:
		return
	}

	ctx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()

	if all {
		s.bindRules(ctx)
	}

	var printers []string

	for _, id := range s.keptPrinters() {
		pb, l := s.st.Blocks[id], s.st.Locks[id]

		switch {
		case l == nil && !all:
		case l == nil && pb.Gone:
		case l == nil && s.frozen(pb, l):
		default:
			printers = append(printers, id)
		}
	}

	if len(printers) == 0 {
		s.save()

		return
	}

	accounts, err := s.trustedAccounts(ctx)
	if err != nil {
		s.log.Warn("blocks: cannot read the accounts; the printers are kept in step at the next look", "error", err)
	}

	trusted := err == nil

	for _, printer := range printers {
		if ctx.Err() != nil {
			s.log.Warn("blocks: out of time; the next look goes on", "printer", s.ledger(printer).Name)

			break
		}

		before := len(s.blocksOn(printer))
		err := s.syncPrinter(ctx, printer, accounts, trusted)
		l := s.st.Locks[printer]

		switch {
		case errors.Is(err, errUntrusted), errors.Is(err, errWaiting):
		case err != nil:
			s.log.Warn("blocks: could not keep a printer's blocks in step; the next look tries again",
				"printer", s.ledger(printer).Name, "error", err)
		case l != nil && l.Lifting:
			delete(s.st.Locks, printer)
			s.log.Info("lock: an unlock cut short was finished", "printer", l.Name)
		}

		if after := len(s.blocksOn(printer)); after != before {
			s.log.Info("blocks: kept in step with the accounts", "printer", s.ledger(printer).Name, "blocked", after, "was", before)
		}

		s.tidy(printer)
	}

	s.save()
}

// KeepBlocks brings every printer's blocks in step now.
func (s *AccountsService) KeepBlocks(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.keepBlocks(ctx)
}

// KeepLocked brings the locked printers' blocks in step now, as the lockTick
// does.
func (s *AccountsService) KeepLocked(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.keep(ctx, false)
}

// RunBlocks keeps the blocks in step until ctx ends: every printer a minute
// after the start and then once a ruleTick, and the locked printers every
// lockTick between.
func (s *AccountsService) RunBlocks(ctx context.Context) {
	if s.cfg.Blocks == nil {
		return
	}

	timer := time.NewTimer(lockFirst)
	defer timer.Stop()

	var last time.Time

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		if now := s.cfg.Now(); now.Sub(last) >= ruleTick {
			s.KeepBlocks(ctx)
			last = now
		} else {
			s.KeepLocked(ctx)
		}

		timer.Reset(lockTick)
	}
}

// ownBlocks are the blocks the bot wrote, by account id, as the sweep's report
// of hand-written grants spells them.
func (s *AccountsService) ownBlocks() map[string]map[string]bool {
	out := map[string]map[string]bool{}

	for printer, pb := range s.st.Blocks {
		for id := range pb.Blocked {
			if out[id] == nil {
				out[id] = map[string]bool{}
			}

			out[id]["blocked on device:"+printer] = true
		}
	}

	return out
}

// published is what the service shows without its writer's lock, which is held
// across calls to the server. Every save replaces it and nothing writes to it,
// so a status answer, the menu and a post wait for nobody.
type published struct {
	locks    map[string]Lock
	needs    map[string]string // the authorization each printer needs, while the bot blocks for it
	rules    []RuleStatus
	blocks   []BlockStatus
	admins   map[string]AdminLink // by chat user
	people   map[string]Person    // by account id
	sweep    *SweepResult         // the last pass
	lastFull time.Time            // when the last full pass began
}

// publish replaces what the service shows, with the writer's lock held.
func (s *AccountsService) publish() {
	locks := make(map[string]Lock, len(s.st.Locks))
	for id, l := range s.st.Locks {
		locks[id] = *l
	}

	admins, people := map[string]AdminLink{}, map[string]Person{}

	for slack, link := range s.st.Admins {
		admins[slack] = *link
		people[strings.TrimPrefix(link.Subject, "user:")] = Person{Chat: slack, Name: link.Username}
	}

	for _, rec := range s.st.Members { // after the admins: a member's own record wins
		if rec.Slack != "" {
			people[rec.AccountID] = Person{Chat: rec.Slack, Name: rec.Username}
		}
	}

	pinned := map[string]string{}
	needs := map[string]string{}

	for id, pb := range s.st.Blocks {
		if pb.Rule == nil {
			continue
		}

		pinned[strings.ToLower(pb.Rule.Printer)] = id

		if s.enforced(pb.Rule.Authorization) {
			needs[id] = pb.Rule.Authorization
		}
	}

	rules := make([]RuleStatus, 0, len(s.cfg.PrinterRules))

	for _, r := range s.cfg.PrinterRules {
		st := RuleStatus{Printer: r.Printer, Authorization: r.Authorization, Enforced: s.enforced(r.Authorization)}

		for _, rec := range s.st.Members {
			if _, h := holdOf(rec, r.Authorization); h != nil {
				st.Holders++
			}
		}

		if id := pinned[strings.ToLower(r.Printer)]; id != "" {
			pb := s.st.Blocks[id]
			st.PrinterID, st.PrinterName, st.Blocked, st.Gone = id, pb.Name, len(pb.Blocked), pb.Gone
		}

		rules = append(rules, st)
	}

	blocks := make([]BlockStatus, 0, len(s.st.Blocks))

	for _, id := range s.keptPrinters() {
		pb, l := s.st.Blocks[id], s.st.Locks[id]

		st := BlockStatus{PrinterID: id, Locked: l.holds()}
		if l != nil {
			st.Name = l.Name
		}

		if pb != nil {
			if pb.Name != "" {
				st.Name = pb.Name
			}

			st.Blocked, st.Gone = len(pb.Blocked), pb.Gone

			if pb.Rule != nil {
				st.Authorization = pb.Rule.Authorization
			}
		}

		if st.Blocked > 0 || st.Locked {
			blocks = append(blocks, st)
		}
	}

	s.view.Store(&published{
		locks: locks, needs: needs, rules: rules, blocks: blocks, admins: admins, people: people,
		sweep: s.st.Sweep.Result, lastFull: s.st.Sweep.Last,
	})
}

// Blocks are the blocks the bot wrote, per printer.
func (s *AccountsService) Blocks() []BlockStatus { return s.view.Load().blocks }

// NeedsOf is the authorization a printer needs beyond an account's, while the
// bot blocks for it, or empty.
func (s *AccountsService) NeedsOf(printer string) string { return s.view.Load().needs[printer] }

// Rules are the printer_authorizations rules as the bot applies them.
func (s *AccountsService) Rules() []RuleStatus { return s.view.Load().rules }

// ruledPrinters are the names of the printers the bot blocks for an
// authorization, sorted, with the writer's lock held.
func (s *AccountsService) ruledPrinters(authorization string) []string {
	if !s.enforced(authorization) {
		return nil
	}

	var names []string

	for id, pb := range s.st.Blocks {
		if pb.Rule != nil && strings.EqualFold(pb.Rule.Authorization, authorization) {
			name := pb.Name
			if name == "" {
				name = id
			}

			names = append(names, name)
		}
	}

	slices.Sort(names)

	return names
}
