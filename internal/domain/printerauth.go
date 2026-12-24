package domain

import (
	"fmt"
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
// This file is the rules, and a record of which members hold each
// authorization a rule names, kept by every check of their member page
// (0.14.0). The blocks that keep the others off those printers are in
// blocks.go (0.15.0).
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

// holdsChange is what one check changed in a record's holds. held are losses
// sweep_max_changes 0 kept back.
type holdsChange struct {
	gained, lost, held []string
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

			switch {
			case at.Sub(first) < recheckAfter:
				h.Missing = []time.Time{first, at}
			case s.cfg.Sweep.MaxChanges == 0: // "changes nothing and only reports"
				h.Missing = []time.Time{first, at}
				ch.held = append(ch.held, name)
			default:
				delete(rec.Holds, key)
				ch.lost = append(ch.lost, name)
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
// at least holdBreakerMin of the members checked held, and that none of their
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

		if held >= holdBreakerMin && still == 0 {
			out[name] = true
		}
	}

	return out
}

// holdFields are a member's authorizations that a rule names, one field each,
// for whoami, with the printers each one opens. page is the check just made,
// or nil when it could not be read. The writer's lock is held.
func (s *AccountsService) holdFields(rec *MemberRecord, page *Membership) []Field {
	var fields []Field

	for _, name := range s.cfg.PrinterRules.Authorizations() {
		_, h := holdOf(rec, name)
		printers := s.ruledPrinters(name)

		value := "no"

		switch {
		case h == nil && len(printers) > 0:
			value = "no, so you cannot use " + orList(printers) + ". Once denhac gives it to you, run " + SlashCommand + " refresh"
		case h == nil:
		case page != nil && !lists(*page, name):
			value = "yes, but your member page does not list it now. If it still does not in a day, the bot takes it away"
		case len(printers) > 0:
			value = "yes, for " + andList(printers)
		default:
			value = "yes"
		}

		fields = append(fields, Field{Label: name, Value: value})
	}

	return fields
}

// andList and orList join names as a sentence does.
func andList(names []string) string { return joinList(names, "and") }
func orList(names []string) string  { return joinList(names, "or") }

func joinList(names []string, word string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}

	return strings.Join(names[:len(names)-1], ", ") + " " + word + " " + names[len(names)-1]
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

// RulesLine says, for the bot command, how the bot applies each rule: the
// printer it is pinned to, how many members hold the authorization, and how
// many accounts are blocked, or why nothing is blocked yet. printers is nil
// when the fleet could not be read.
func RulesLine(rules []RuleStatus, printers []Printer) string {
	parts := make([]string, 0, len(rules))

	for _, r := range rules {
		label := r.Printer
		if r.PrinterName != "" {
			label = r.PrinterName
		}

		var here *Printer

		for i := range printers {
			if r.PrinterID != "" && printers[i].ID == r.PrinterID {
				here, label = &printers[i], printers[i].Label()
			}
		}

		verb := " hold it"
		if r.Holders == 1 {
			verb = " holds it"
		}

		part := label + " needs " + r.Authorization + " (" + count(r.Holders, "member") + verb + ")"

		switch {
		case r.PrinterID == "" && printers != nil && !slices.ContainsFunc(printers, func(p Printer) bool {
			return p.ID == r.Printer || (p.Name != "" && strings.EqualFold(p.Name, r.Printer))
		}):
			part += ", not on the server yet"
			if near := similar(r.Printer, printers); len(near) > 0 {
				part += " (no printer is named exactly that; similar: " + strings.Join(near, ", ") + ")"
			}
		case r.Gone:
			part += ", but the printer is not on the server's list for the bot any more; its " + count(r.Blocked, "block") +
				" are left as they are"
		case r.PrinterID == "":
			part += ", not applied yet; the bot looks once a day, and a minute after a restart"
		case !r.Enforced:
			part += ", applied once the sweep has read every member's page, a few minutes after a start"
		default:
			part += ", " + count(r.Blocked, "account") + " blocked"
		}

		if here != nil && here.ID != r.Printer && !strings.EqualFold(here.Name, r.Printer) {
			part += ". printer_authorizations still calls it \"" + r.Printer + "\": rename it there too"
		}

		parts = append(parts, part)
	}

	return strings.Join(parts, "; ") + "."
}

// BlocksLine says, for the bot command, which printers carry blocks the bot
// wrote, how many, and why: "none" when there are none, which is what to wait
// for before going back to a release before 0.15.0.
func BlocksLine(blocks []BlockStatus) string {
	if len(blocks) == 0 {
		return "none"
	}

	parts := make([]string, 0, len(blocks))

	for _, b := range blocks {
		name := b.Name
		if name == "" {
			name = b.PrinterID
		}

		var why []string
		if b.Locked {
			why = append(why, "locked")
		}

		if b.Authorization != "" {
			why = append(why, "needs "+b.Authorization)
		}

		part := name + ": " + count(b.Blocked, "account")
		if len(why) > 0 {
			part += " (" + strings.Join(why, ", ") + ")"
		}

		if b.Excepted > 0 {
			part += ", " + count(b.Excepted, "account") + " let through by hand"
		}

		if b.Gone {
			part += ", not on the server's list for the bot"
		}

		parts = append(parts, part)
	}

	return strings.Join(parts, "; ")
}
