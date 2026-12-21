package domain

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// This file is printers that need another authorization (docs/design.md,
// "Printers that need another authorization"). An account needs the site's
// own authorization, "3D Printer User" at denhac, and that is enough for most
// printers. A printer the setting printer_authorizations names needs one more
// as well, such as "Multi Tool 3D Printer User".
//
// What is here is the groundwork (0.14.0): the rules, and a record of which
// members hold each authorization a rule names, kept by every check of their
// member page. Keeping the others off those printers comes next, with the
// blocks a lock already writes. Until then a rule changes nobody's access.
//
// A check adds an authorization at once, whoever asked for it: the person's
// own signup, password, link or whoami (refresh), or the sweep. Only the sweep
// takes one away, and only on a second check at least recheckAfter after the
// first that did not list it, as a lapse works.

// PrinterRule is one printer that needs an authorization beyond an account's.
type PrinterRule struct {
	// Printer is the printer's id, or its name as the server shows it.
	Printer string `json:"printer"`
	// Authorization is the name the member page lists.
	Authorization string `json:"authorization"`
}

// PrinterRules are the printer_authorizations setting.
type PrinterRules []PrinterRule

// Needs is the authorization a printer needs beyond an account's, or empty
// for a printer any account may use. A rule names the printer's id, or its
// name with case ignored; an id wins.
func (rules PrinterRules) Needs(p Printer) string {
	if r, ok := rules.of(p); ok {
		return r.Authorization
	}

	return ""
}

// of is the rule that names a printer.
func (rules PrinterRules) of(p Printer) (PrinterRule, bool) {
	for _, r := range rules {
		if r.Printer == p.ID {
			return r, true
		}
	}

	for _, r := range rules {
		if p.Name != "" && strings.EqualFold(r.Printer, p.Name) {
			return r, true
		}
	}

	return PrinterRule{}, false
}

// Authorizations are the authorizations the rules name, each once, sorted.
func (rules PrinterRules) Authorizations() []string {
	var out []string

	for _, r := range rules {
		if !slices.ContainsFunc(out, func(a string) bool { return strings.EqualFold(a, r.Authorization) }) {
			out = append(out, r.Authorization)
		}
	}

	slices.Sort(out)

	return out
}

// Hold is an authorization a rule names, which a member's page listed.
type Hold struct {
	// Since is the first check that listed it.
	Since time.Time `json:"since"`
	// Missing are the first and the latest of the sweep's checks in a row
	// whose page did not list it. Any check that lists it clears them.
	Missing []time.Time `json:"missing,omitempty"`
}

// lists is whether a member page listed the authorization, case ignored.
func lists(m Membership, authorization string) bool {
	return slices.ContainsFunc(m.Authorizations, func(a string) bool {
		return strings.EqualFold(strings.TrimSpace(a), authorization)
	})
}

// holdOf is a record's hold of an authorization, and the key it is kept
// under, whatever its case.
func holdOf(rec *MemberRecord, authorization string) (string, *Hold) {
	for key, h := range rec.Holds {
		if strings.EqualFold(key, authorization) {
			return key, h
		}
	}

	return "", nil
}

// missingHolds is whether the sweep has seen the page without an
// authorization the record holds, and must look again.
func (r *MemberRecord) missingHolds() bool {
	for _, h := range r.Holds {
		if len(h.Missing) > 0 {
			return true
		}
	}

	return false
}

// holdsChange is what one check changed in a record's holds.
type holdsChange struct {
	gained, lost []string
}

// noteHolds keeps what one check of a member page found about the
// authorizations the rules name. Any check adds one the page lists. Only the
// sweep takes one away: a second check without it, at least recheckAfter
// after the first. distrust names authorizations whose absence the pass does
// not count against anyone. An authorization no rule names any more is
// forgotten.
func (s *AccountsService) noteHolds(rec *MemberRecord, m Membership, at time.Time, sweep bool, distrust map[string]bool) holdsChange {
	var ch holdsChange

	names := s.cfg.PrinterRules.Authorizations()

	for key := range rec.Holds {
		if !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, key) }) {
			delete(rec.Holds, key)
		}
	}

	for _, name := range names {
		key, h := holdOf(rec, name)

		switch {
		case lists(m, name) && h == nil:
			if rec.Holds == nil {
				rec.Holds = map[string]*Hold{}
			}

			rec.Holds[name] = &Hold{Since: at}
			ch.gained = append(ch.gained, name)
		case lists(m, name):
			h.Missing = nil

			if key != name { // kept under the rule's own spelling
				delete(rec.Holds, key)
				rec.Holds[name] = h
			}
		case h == nil, !sweep, distrust[name]:
			// Not held; or a check on request, which only adds; or a pass
			// that does not believe the page.
		default:
			first := at
			if len(h.Missing) > 0 {
				first = h.Missing[0]
			}

			if at.Sub(first) >= recheckAfter {
				delete(rec.Holds, key)
				ch.lost = append(ch.lost, name)
			} else {
				h.Missing = []time.Time{first, at}
			}
		}
	}

	if len(rec.Holds) == 0 {
		rec.Holds = nil
	}

	return ch
}

// noteRequest keeps what a person's own check of their page found, with the
// writer's lock held. It adds the authorizations the page lists, and takes
// none away. It answers the ones it added, and the caller saves.
func (s *AccountsService) noteRequest(rec *MemberRecord, m Membership, via string) []string {
	ch := s.noteHolds(rec, m, s.cfg.Now(), false, nil)

	for _, name := range ch.gained {
		s.log.Info("authorization recorded", "member", rec.Username, "authorization", name, "via", via)
	}

	return ch.gained
}

// distrusted are the authorizations a full pass takes from nobody: each that
// at least breakerMin of the members checked held, and that none of their
// pages lists now. That is an authorization renamed at denhac, or a changed
// page, rather than all of them losing it at once.
func (s *AccountsService) distrusted(checks map[string]checked, full bool) map[string]bool {
	if !full {
		return nil
	}

	out := map[string]bool{}

	for _, name := range s.cfg.PrinterRules.Authorizations() {
		held, still := 0, 0

		for code, c := range checks {
			rec := s.st.Members[code]
			if rec == nil || c.err != nil {
				continue
			}

			if _, h := holdOf(rec, name); h == nil {
				continue
			}

			held++

			if lists(c.m, name) {
				still++
			}
		}

		if held >= breakerMin && still == 0 {
			out[name] = true
		}
	}

	return out
}

// Holders are how many members hold each authorization a rule names, as a
// copy, for the bot command.
func (s *AccountsService) Holders() map[string]int {
	s.pending.Lock()
	defer s.pending.Unlock()

	return maps.Clone(s.holders)
}

// publishHolders counts the holders for Holders. It runs at every save, with
// the writer's lock held.
func (s *AccountsService) publishHolders() {
	names := s.cfg.PrinterRules.Authorizations()

	view := make(map[string]int, len(names))
	for _, name := range names {
		view[name] = 0
	}

	for _, rec := range s.st.Members {
		for _, name := range names {
			if _, h := holdOf(rec, name); h != nil {
				view[name]++
			}
		}
	}

	s.pending.Lock()
	s.holders = view
	s.pending.Unlock()
}

// holdFields are a member's authorizations that a rule names, one field each,
// for whoami. page is the check just made, or nil when it could not be read.
func (s *AccountsService) holdFields(rec *MemberRecord, page *Membership) []Field {
	var fields []Field

	for _, name := range s.cfg.PrinterRules.Authorizations() {
		_, h := holdOf(rec, name)

		value := "no"

		switch {
		case h == nil:
		case page != nil && !lists(*page, name):
			value = "yes, but your member page does not list it now. If it still does not in a day, the bot takes it away"
		default:
			value = "yes"
		}

		fields = append(fields, Field{Label: name, Value: value})
	}

	return fields
}

// holdLookup are a member's authorizations that a rule names, for lookup.
func (s *AccountsService) holdLookup(rec *MemberRecord, now time.Time) []Field {
	var fields []Field

	for _, name := range s.cfg.PrinterRules.Authorizations() {
		_, h := holdOf(rec, name)

		value := "no"
		if h != nil {
			value = "since " + clock(h.Since, now)
			if len(h.Missing) > 0 {
				value += fmt.Sprintf("; the sweep has not seen it on the page since %s", clock(h.Missing[0], now))
			}
		}

		fields = append(fields, Field{Label: name, Value: value})
	}

	return fields
}

// RulesLine says, for the bot command, which printers need which
// authorization, how many members hold each, and which printers the server
// does not have yet. printers is nil when the fleet could not be read.
func RulesLine(rules PrinterRules, holders map[string]int, printers []Printer) string {
	parts := make([]string, 0, len(rules))

	for _, r := range rules {
		label := r.Printer
		found := printers == nil

		for _, p := range printers {
			if got, ok := (PrinterRules{r}).of(p); ok && got == r {
				label, found = p.Label(), true

				break
			}
		}

		part := label + " needs " + r.Authorization
		if n, ok := holders[r.Authorization]; ok {
			verb := " hold it)"
			if n == 1 {
				verb = " holds it)"
			}

			part += " (" + count(n, "member") + verb
		}

		if !found {
			part += ", not on the server yet"
		}

		parts = append(parts, part)
	}

	return strings.Join(parts, "; ") + ". Recorded only: keeping the others off these printers comes in a later version."
}
