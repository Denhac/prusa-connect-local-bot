package domain

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const multi = "Multi Tool 3D Printer User"

// withRules gives the world one printer that needs Multi Tool 3D Printer User.
func (w *world) withRules() {
	w.svc.cfg.PrinterRules = PrinterRules{{Printer: "XL Multi", Authorization: multi}}
}

// holder is a member page that lists both authorizations.
func holder(code, name string) Membership {
	m := member(code, name)
	m.Authorizations = append(m.Authorizations, multi)

	return m
}

func (w *world) holdsMulti(codes ...string) {
	if w.verifier.byCode == nil {
		w.verifier.byCode = map[string]Membership{}
	}

	for _, code := range codes {
		w.verifier.byCode[code] = holder(code, code)
	}
}

func holds(rec *MemberRecord) bool {
	_, h := holdOf(rec, multi)

	return h != nil
}

func TestPrinterRules(t *testing.T) {
	rules := PrinterRules{
		{Printer: "XL Multi", Authorization: multi},
		{Printer: "printer-7", Authorization: "Laser Cutter User"},
		{Printer: "Core One", Authorization: "multi tool 3d printer user"},
	}

	for _, c := range []struct {
		p    Printer
		want string
	}{
		{Printer{ID: "printer-1", Name: "xl multi"}, multi},
		{Printer{ID: "printer-7", Name: "XL Multi"}, "Laser Cutter User"}, // an id wins over a name
		{Printer{ID: "printer-2", Name: "MK4S Blue"}, ""},
		{Printer{ID: "printer-3"}, ""},
	} {
		if got := rules.Needs(c.p); got != c.want {
			t.Errorf("%+v needs %q, want %q", c.p, got, c.want)
		}
	}

	if got := rules.Authorizations(); len(got) != 2 || got[0] != "Laser Cutter User" || got[1] != multi {
		t.Errorf("the authorizations are %q: each once, case ignored, sorted", got)
	}
}

// TestSignupRecordsAnAuthorization keeps what the page listed at signup, and
// only the authorizations a rule names.
func TestSignupRecordsAnAuthorization(t *testing.T) {
	w := newWorld(t)
	w.withRules()

	m := holder("ABCD", "Example User")
	m.Authorizations = append(m.Authorizations, "Laser Cutter User")
	w.verifier.bySlack["U1"] = m

	w.svc.Signup(context.Background(), Request{User: "U1"}, &fakeUI{})

	rec := w.saved.Members["ABCD"]
	if rec == nil || len(rec.Holds) != 1 || !holds(rec) || !rec.Holds[multi].Since.Equal(start) {
		t.Fatalf("the record holds %+v", rec)
	}

	if got := w.svc.Rules(); len(got) != 1 || got[0].Holders != 1 {
		t.Errorf("Rules is %+v", got)
	}
}

// TestRefreshAddsAndNeverTakes records an authorization the page lists now,
// and takes none away: that is the sweep's.
func TestRefreshAddsAndNeverTakes(t *testing.T) {
	w := newWorld(t)
	w.withRules()
	w.svc.Signup(context.Background(), Request{User: "U1"}, &fakeUI{})

	if got := ask(w.bot(), Request{User: "U1", Text: "refresh"}); fieldOf(Modal{Fields: got.Fields}, multi) != "no" {
		t.Fatalf("before the authorization, refresh answered %s", text(got))
	}

	w.at(time.Hour)
	w.verifier.bySlack["U1"] = holder("ABCD", "Example User")

	got := ask(w.bot(), Request{User: "U1", Text: "refresh"})
	if !strings.Contains(text(got), "Recorded now: "+multi) || fieldOf(Modal{Fields: got.Fields}, multi) != "yes" {
		t.Fatalf("refresh answered %s", text(got))
	}

	if rec := w.saved.Members["ABCD"]; !holds(rec) || !rec.Holds[multi].Since.Equal(start.Add(time.Hour)) {
		t.Fatalf("the saved record holds %+v", rec.Holds)
	}

	// The page drops it: whoami says so, and changes nothing.
	w.verifier.bySlack["U1"] = member("ABCD", "Example User")

	got = ask(w.bot(), Request{User: "U1", Text: "whoami"})
	if v := fieldOf(Modal{Fields: got.Fields}, multi); !strings.HasPrefix(v, "yes, but") {
		t.Errorf("whoami says %q of an authorization the page no longer lists", v)
	}

	if rec := w.svc.st.Members["ABCD"]; !holds(rec) || len(rec.Holds[multi].Missing) != 0 {
		t.Errorf("a check on request took something away: %+v", rec.Holds[multi])
	}
}

// TestSweepTakesAnAuthorizationOnTheSecondCheck takes an authorization away
// only on a second check without it, at least 20 h after the first, as a
// lapse works; a check that lists it again clears the first.
func TestSweepTakesAnAuthorizationOnTheSecondCheck(t *testing.T) {
	w := newWorld(t)
	w.withRules()
	w.held("ABCD", RoleOperator)
	w.holdsMulti("ABCD")

	if res := w.sweep(t, time.Hour); res.Gained != 1 || !holds(w.svc.st.Members["ABCD"]) {
		t.Fatalf("the sweep did not record it: %+v", res)
	}

	w.qualifies("ABCD") // the page no longer lists it

	if res := w.sweep(t, 25*time.Hour); !res.Full || res.Lost != 0 || !holds(w.svc.st.Members["ABCD"]) {
		t.Fatalf("one check took it away: %+v", res)
	}

	if res := w.sweep(t, 35*time.Hour); res != (SweepResult{}) {
		t.Fatalf("a pass 10 h on did something: %+v", res)
	}

	res := w.sweep(t, 45*time.Hour)
	if res.Full || res.Checked != 1 || res.Lost != 1 || holds(w.svc.st.Members["ABCD"]) {
		t.Fatalf("the recheck 20 h on: %+v, holds %+v", res, w.svc.st.Members["ABCD"].Holds)
	}

	if w.role("ABCD") != RoleOperator {
		t.Errorf("losing an authorization changed the role to %s", w.role("ABCD"))
	}

	if !strings.Contains(w.svc.SweepStatus(), "printer authorizations 0 recorded and 1 gone") {
		t.Errorf("bot says %q", w.svc.SweepStatus())
	}

	// Listed again before the second check: nothing is taken.
	w.holdsMulti("ABCD")
	w.sweep(t, 70*time.Hour)
	w.qualifies("ABCD")
	w.sweep(t, 94*time.Hour)
	w.holdsMulti("ABCD")
	w.sweep(t, 118*time.Hour)

	if rec := w.svc.st.Members["ABCD"]; !holds(rec) || len(rec.Holds[multi].Missing) != 0 {
		t.Errorf("a check that lists it again did not clear the first: %+v", rec.Holds)
	}
}

// TestSweepCannotTellKeepsAuthorizations changes nothing on a page it cannot
// read.
func TestSweepCannotTellKeepsAuthorizations(t *testing.T) {
	w := newWorld(t)
	w.withRules()
	w.held("ABCD", RoleOperator).Holds = map[string]*Hold{multi: {Since: start}}
	w.verifier.codeErr = errors.New("denhac is down")

	w.sweep(t, time.Hour)
	w.sweep(t, 30*time.Hour)

	if rec := w.svc.st.Members["ABCD"]; !holds(rec) || len(rec.Holds[multi].Missing) != 0 {
		t.Errorf("a page that could not be read changed %+v", rec.Holds)
	}
}

// TestSweepBreakerForAnAuthorization takes an authorization from nobody when
// every member who held it loses it in one pass.
func TestSweepBreakerForAnAuthorization(t *testing.T) {
	w := newWorld(t)
	w.withRules()

	codes := []string{"AAAA", "BBBB", "CCCC", "DDDD"}
	for _, code := range codes {
		w.held(code, RoleOperator).Holds = map[string]*Hold{multi: {Since: start}}
	}

	w.qualifies(codes...) // renamed at denhac: no page lists the old name

	res := w.sweep(t, time.Hour)
	if !strings.Contains(res.Problem, "its name may have changed") || res.Qualify != 4 {
		t.Fatalf("the pass: %+v", res)
	}

	for _, code := range codes {
		if rec := w.svc.st.Members[code]; !holds(rec) || len(rec.Holds[multi].Missing) != 0 {
			t.Errorf("%s: the breaker counted a check: %+v", code, rec.Holds)
		}
	}

	// One of them still holds it: the others' checks count.
	w.holdsMulti("AAAA")

	if w.sweep(t, 25*time.Hour); len(w.svc.st.Members["BBBB"].Holds[multi].Missing) == 0 {
		t.Errorf("a pass where one member still holds it did not count the others")
	}
}

// TestAnAuthorizationNoRuleNamesIsForgotten keeps only what a rule names.
func TestAnAuthorizationNoRuleNamesIsForgotten(t *testing.T) {
	w := newWorld(t)
	w.withRules()
	w.held("ABCD", RoleOperator).Holds = map[string]*Hold{"Laser Cutter User": {Since: start}, "multi tool 3d printer user": {Since: start}}
	w.holdsMulti("ABCD")

	w.sweep(t, time.Hour)

	rec := w.svc.st.Members["ABCD"]
	if len(rec.Holds) != 1 || rec.Holds[multi] == nil || !rec.Holds[multi].Since.Equal(start) {
		t.Errorf("the record holds %+v; want only %q, kept since it was first seen", rec.Holds, multi)
	}

	w.svc.cfg.PrinterRules = nil
	w.sweep(t, 30*time.Hour)

	if rec := w.svc.st.Members["ABCD"]; rec.Holds != nil {
		t.Errorf("with no rules, the record still holds %+v", rec.Holds)
	}
}

func TestLookupShowsAuthorizations(t *testing.T) {
	w := newWorld(t)
	w.withRules()
	linkAs(t, w, "UADMIN", "user:admin1")
	w.verifier.bySlack["U1"] = holder("ABCD", "Example User")
	w.svc.Signup(context.Background(), Request{User: "U1"}, &fakeUI{})

	got := w.svc.Lookup(context.Background(), Request{User: "UADMIN"}, []string{"abcd"})
	if v := fieldOf(Modal{Fields: got.Fields}, multi); !strings.HasPrefix(v, "since ") {
		t.Errorf("lookup shows %q for %s", v, multi)
	}
}

func TestRulesLine(t *testing.T) {
	rules := []RuleStatus{
		{Printer: "XL Multi", Authorization: multi, Holders: 1},
		{Printer: "Core One", Authorization: multi, Holders: 1, PrinterID: "printer-9", PrinterName: "Core One", Blocked: 4, Enforced: true},
		{Printer: "Big One", Authorization: multi, PrinterID: "printer-8", PrinterName: "Big One"},
	}
	printers := []Printer{{ID: "printer-9", Name: "Core One INDX"}, {ID: "printer-8", Name: "Big One"}}

	got := RulesLine(rules, printers)
	want := "XL Multi needs " + multi + " (1 member holds it), not on the server yet; " +
		"Core One INDX needs " + multi + " (1 member holds it), 4 accounts blocked. " +
		`printer_authorizations still calls it "Core One": rename it there too; ` +
		"Big One needs " + multi + " (0 members hold it), applied once the sweep has read every member's page, a few minutes after a start."

	if got != want {
		t.Errorf("with the fleet:\n got %q\nwant %q", got, want)
	}

	if got := RulesLine(rules[:1], nil); strings.Contains(got, "not on the server") || !strings.Contains(got, "not applied yet; the bot looks once a day, and a minute after a restart") {
		t.Errorf("without the fleet: %q", got)
	}
}

// bot is a Bot over the world's account service.
func (w *world) bot() *Bot {
	return NewBot(BotConfig{
		Fleet: fakeFleet{}, Accounts: w.svc, Now: func() time.Time { return w.clock },
		Health: func() Health { return Health{} },
	})
}

func TestBotStatusShowsPrinterRules(t *testing.T) {
	fleet := fakeFleet{printers: []Printer{{ID: "a", Name: "MK4S Blue"}}}
	health := Health{Rules: []RuleStatus{{Printer: "XL Multi", Authorization: multi, Holders: 2}}}

	got := BotStatus(context.Background(), health, fleet, start)
	if v := fieldOf(Modal{Fields: got.Fields}, "Printer authorizations"); v != "XL Multi needs "+multi+" (2 members hold it), not on the server yet." {
		t.Errorf("bot says %q", v)
	}

	got = BotStatus(context.Background(), Health{}, fleet, start)
	if v := fieldOf(Modal{Fields: got.Fields}, "Printer authorizations"); v != "" {
		t.Errorf("with no rules, bot says %q", v)
	}
}
