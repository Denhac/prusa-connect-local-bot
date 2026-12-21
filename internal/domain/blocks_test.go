package domain

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"
)

// newRuleWorld is lockWorld with a rule: XL needs Multi Tool 3D Printer User.
// ABCD's page lists it. EFGH (lapsed) and the drift operator x1 do not hold
// it; the display's viewer account is not the bot's and cannot print.
func newRuleWorld(t *testing.T) *lockWorld {
	t.Helper()

	lw := newLockWorld(t)
	lw.svc.cfg.PrinterRules = PrinterRules{{Printer: "XL", Authorization: multi}}
	lw.svc.cfg.Fleet = fakeFleet{printers: []Printer{{ID: blue, Name: "MK4S Blue"}, {ID: xl, Name: "XL"}}}
	lw.holdsMulti("ABCD")

	return lw
}

var ruledOut = []string{"acct-EFGH", "x1"}

// TestARuleBlocksTheOthers pins the rule to XL at once, blocks nobody until a
// full sweep has read every member's page, and then blocks every account but
// those of the members who hold the authorization.
func TestARuleBlocksTheOthers(t *testing.T) {
	lw := newRuleWorld(t)
	ctx := context.Background()

	lw.svc.KeepBlocks(ctx)

	if b := lw.blocks.blocked(xl); len(b) != 0 {
		t.Fatalf("blocked %v before the sweep read anyone's page", b)
	}

	if r := lw.svc.Rules(); len(r) != 1 || r[0].PrinterID != xl || r[0].Enforced {
		t.Fatalf("before the sweep the rule is %+v", r)
	}

	if res := lw.sweep(t, time.Hour); !res.Full || res.Gained != 1 {
		t.Fatalf("the first look: %+v", res)
	}

	if b := lw.blocks.blocked(xl); !slices.Equal(b, ruledOut) {
		t.Errorf("after the sweep XL blocks %v, want %v", b, ruledOut)
	}

	if b := lw.blocks.blocked(blue); len(b) != 0 {
		t.Errorf("a printer no rule names blocks %v", b)
	}

	if r := lw.svc.Rules(); r[0].Blocked != 2 || !r[0].Enforced || r[0].Holders != 1 || lw.svc.NeedsOf(xl) != multi {
		t.Errorf("after the sweep the rule is %+v, NeedsOf %q", r, lw.svc.NeedsOf(xl))
	}

	status := text(lw.bot.statusOf(ctx, []Printer{{ID: xl, Name: "XL", Connected: true, State: "IDLE"}}))
	if !strings.Contains(status, "needs "+multi) {
		t.Errorf("status said %q", status)
	}

	// A start with the authorization already read is no early full pass.
	if res := lw.sweep(t, 2*time.Hour); res != (SweepResult{}) {
		t.Errorf("a look an hour on did %+v", res)
	}
}

// TestSignupAndRefreshApplyAtOnce blocks a member who signs up without the
// authorization, and lets them through as soon as refresh reads it.
func TestSignupAndRefreshApplyAtOnce(t *testing.T) {
	lw := newRuleWorld(t)
	lw.sweep(t, time.Hour)

	lw.verifier.bySlack["U3"] = member("IJKL", "New Person")
	lw.svc.Signup(context.Background(), Request{User: "U3"}, &fakeUI{})

	rec := lw.svc.st.Members["IJKL"]
	if rec == nil || !lw.blocks.on[xl][rec.AccountID] {
		t.Fatalf("a signup without the authorization is not blocked: %v", lw.blocks.blocked(xl))
	}

	got := ask(lw.bot, Request{User: "U3", Text: "whoami"})
	if v := fieldOf(Modal{Fields: got.Fields}, multi); !strings.HasPrefix(v, "no, so you cannot use XL. Once denhac gives it to you, run /prusaconnect refresh") {
		t.Errorf("whoami says %q", v)
	}

	lw.verifier.bySlack["U3"] = holder("IJKL", "New Person")
	got = ask(lw.bot, Request{User: "U3", Text: "refresh"})

	if lw.blocks.on[xl][rec.AccountID] {
		t.Errorf("refresh did not let the new holder through: %v", lw.blocks.blocked(xl))
	}

	if v := fieldOf(Modal{Fields: got.Fields}, multi); v != "yes, for XL" {
		t.Errorf("refresh says %q", v)
	}
}

// TestALostAuthorizationIsBlockedAgain blocks a member once the sweep has
// taken the authorization away, on the second check without it.
func TestALostAuthorizationIsBlockedAgain(t *testing.T) {
	lw := newRuleWorld(t)
	lw.sweep(t, time.Hour)
	lw.qualifies("ABCD") // the page no longer lists it

	lw.sweep(t, 25*time.Hour)

	if lw.blocks.on[xl]["acct-ABCD"] {
		t.Fatal("one check without it blocked the member")
	}

	if res := lw.sweep(t, 45*time.Hour); res.Lost != 1 || !lw.blocks.on[xl]["acct-ABCD"] {
		t.Errorf("the second check: %+v, XL blocks %v", res, lw.blocks.blocked(xl))
	}
}

// TestALockOnARuledPrinter blocks the holders too while XL is locked. The
// unlock gives it back to the holders alone, and an account an admin let
// through during the lock is blocked again by the rule.
func TestALockOnARuledPrinter(t *testing.T) {
	lw := newRuleWorld(t)
	ctx := context.Background()
	lw.sweep(t, time.Hour)

	if got := lw.confirm(t, "UADMIN", "lock XL class"); !strings.Contains(got, "3 accounts blocked") {
		t.Errorf("the lock said %q", got)
	}

	if b := lw.blocks.blocked(xl); !slices.Equal(b, lockedOut) {
		t.Fatalf("locked, XL blocks %v, want %v", b, lockedOut)
	}

	// The teacher, EFGH, is let through for the class by hand.
	delete(lw.blocks.on[xl], "acct-EFGH")
	lw.svc.KeepBlocks(ctx)

	if lw.blocks.on[xl]["acct-EFGH"] || lw.svc.st.Locks[xl].Allowed["acct-EFGH"] == "" {
		t.Fatalf("a block lifted by hand during the lock: XL blocks %v", lw.blocks.blocked(xl))
	}

	got := lw.confirm(t, "UADMIN", "unlock XL")
	if !strings.Contains(got, "Members with "+multi+" can use it again") {
		t.Errorf("the unlock said %q", got)
	}

	if b := lw.blocks.blocked(xl); !slices.Equal(b, ruledOut) {
		t.Errorf("after the unlock XL blocks %v, want %v: the holder through, the class's exception over", b, ruledOut)
	}

	if post := text(lw.chat.posts[len(lw.chat.posts)-1]); !strings.Contains(post, "Members with "+multi+" can use it again") {
		t.Errorf("#bots was told %q", post)
	}

	if pb := lw.saved.Blocks[xl]; pb == nil || pb.Rule == nil || len(pb.Blocked) != 2 {
		t.Errorf("the record after the unlock: %+v", pb)
	}
}

// TestAnExceptionByHandUnderARule lets one account keep a ruled printer when
// an admin lifts its block by hand, while the rule names the printer. Taking
// the rule away lifts every block the bot wrote for it.
func TestAnExceptionByHandUnderARule(t *testing.T) {
	lw := newRuleWorld(t)
	ctx := context.Background()
	lw.sweep(t, time.Hour)

	delete(lw.blocks.on[xl], "x1")
	lw.svc.KeepBlocks(ctx)

	if lw.blocks.on[xl]["x1"] || lw.saved.Blocks[xl].Excepted["x1"] != "drift" {
		t.Fatalf("a block lifted by hand was written again: %v, %+v", lw.blocks.blocked(xl), lw.saved.Blocks[xl])
	}

	// An account list without the bot's own blocks no one: not even a new
	// operator.
	lw.accounts.list = slices.DeleteFunc(lw.accounts.list, func(a Account) bool { return a.Username == "slackbot" })
	lw.accounts.list = append(lw.accounts.list, Account{ID: "x3", Username: "another", Role: RoleOperator})
	lw.svc.KeepBlocks(ctx)

	if b := lw.blocks.blocked(xl); !slices.Equal(b, []string{"acct-EFGH"}) {
		t.Fatalf("with an untrusted account list XL blocks %v", b)
	}

	lw.accounts.list = append(lw.accounts.list, Account{ID: "bot", Username: "slackbot", Role: RoleAdmin})
	lw.svc.KeepBlocks(ctx)

	if b := lw.blocks.blocked(xl); !slices.Equal(b, []string{"acct-EFGH", "x3"}) {
		t.Fatalf("trusted again, XL blocks %v", b)
	}

	// The rule gone: the bot lifts its blocks, which needs no account list.
	lw.svc.cfg.PrinterRules = nil
	lw.svc.KeepBlocks(ctx)

	if b := lw.blocks.blocked(xl); len(b) != 0 {
		t.Errorf("with no rule XL blocks %v", b)
	}

	if pb, ok := lw.saved.Blocks[xl]; ok {
		t.Errorf("the record of a printer with nothing left: %+v", pb)
	}
}

// TestARuleStaysPinnedToItsPrinter keeps blocking a printer renamed on the
// server, and keeps the pins while the fleet cannot be read. A printer gone
// from the server is forgotten.
func TestARuleStaysPinnedToItsPrinter(t *testing.T) {
	lw := newRuleWorld(t)
	ctx := context.Background()
	lw.sweep(t, time.Hour)

	renamed := []Printer{{ID: blue, Name: "MK4S Blue"}, {ID: xl, Name: "XL Multi Tool"}}
	lw.svc.cfg.Fleet = fakeFleet{printers: renamed}
	lw.svc.KeepBlocks(ctx)

	if b := lw.blocks.blocked(xl); !slices.Equal(b, ruledOut) {
		t.Fatalf("after a rename XL blocks %v", b)
	}

	if line := RulesLine(lw.svc.Rules(), renamed); !strings.Contains(line, `XL Multi Tool needs`) ||
		!strings.Contains(line, `printer_authorizations still calls it "XL": rename it there too`) {
		t.Errorf("bot says %q", line)
	}

	lw.svc.cfg.Fleet = fakeFleet{err: errors.New("not ready")}
	lw.svc.KeepBlocks(ctx)

	if b := lw.blocks.blocked(xl); !slices.Equal(b, ruledOut) || lw.svc.NeedsOf(xl) != multi {
		t.Fatalf("without the fleet XL blocks %v", b)
	}

	// Gone from the bot's list: retired on beta.4, which keeps its grants, or
	// out of the module's sight. The record stays, and nothing is lifted.
	withdraws := lw.blocks.withdraws
	lw.svc.cfg.Fleet = fakeFleet{printers: renamed[:1]}
	lw.svc.KeepBlocks(ctx)

	pb := lw.saved.Blocks[xl]
	if pb == nil || !pb.Gone || len(pb.Blocked) != 2 || lw.blocks.withdraws != withdraws || !slices.Equal(lw.blocks.blocked(xl), ruledOut) {
		t.Fatalf("a printer gone from the list: record %+v, %d withdrawals", pb, lw.blocks.withdraws-withdraws)
	}

	if line := BlocksLine(lw.svc.Blocks()); !strings.Contains(line, "XL Multi Tool: 2 accounts (needs "+multi+"), not on the server's list for the bot") {
		t.Errorf("bot's blocks line: %q", line)
	}

	if line := RulesLine(lw.svc.Rules(), renamed[:1]); !strings.Contains(line, "not on the server's list for the bot any more; its 2 blocks are left as they are") {
		t.Errorf("bot's rule line: %q", line)
	}

	lw.svc.cfg.Fleet = fakeFleet{printers: renamed}
	lw.svc.KeepBlocks(ctx)

	if pb := lw.saved.Blocks[xl]; pb.Gone || !slices.Equal(lw.blocks.blocked(xl), ruledOut) {
		t.Errorf("back on the list: %+v, XL blocks %v", pb, lw.blocks.blocked(xl))
	}
}

// TestLockBlocksFromBeforeAreMoved reads a lock as 0.13.0 and 0.14.0 kept it,
// with its blocks on the lock, into the printer's record.
func TestLockBlocksFromBeforeAreMoved(t *testing.T) {
	w := newWorld(t)
	old := MembersState{Locks: map[string]*Lock{blue: {
		Name: "MK4S Blue", By: "UADMIN", At: start,
		Blocked: map[string]string{"x1": "drift"}, Writing: map[string]string{"acct-ABCD": "abcd"},
	}}}

	svc := NewAccountsService(w.svc.cfg, old)

	pb := svc.st.Blocks[blue]
	if pb == nil || pb.Blocked["x1"] != "drift" || pb.Writing["acct-ABCD"] != "abcd" || pb.Name != "MK4S Blue" {
		t.Fatalf("the printer's record is %+v", pb)
	}

	if l := svc.st.Locks[blue]; l.Blocked != nil || l.Writing != nil || l.Reason != "" || l.By != "UADMIN" {
		t.Errorf("the lock is %+v", l)
	}
}

// TestARuleWithTheSweepOff applies at once: no sweep will read the pages.
func TestARuleWithTheSweepOff(t *testing.T) {
	lw := newRuleWorld(t)
	lw.svc.cfg.Sweep.Interval = 0
	lw.svc.st.Members["ABCD"].Holds = map[string]*Hold{multi: {Since: start}}

	lw.svc.KeepBlocks(context.Background())

	if b := lw.blocks.blocked(xl); !slices.Equal(b, ruledOut) {
		t.Errorf("with the sweep off XL blocks %v", b)
	}
}

// countingFleet counts its reads.
type countingFleet struct {
	fakeFleet
	reads *int
}

func (f countingFleet) Printers(ctx context.Context) ([]Printer, error) {
	*f.reads++

	return f.fakeFleet.Printers(ctx)
}

// enforcedWorld is newRuleWorld after its first full sweep: XL blocks EFGH
// and x1.
func enforcedWorld(t *testing.T) *lockWorld {
	t.Helper()

	lw := newRuleWorld(t)
	lw.sweep(t, time.Hour)

	if b := lw.blocks.blocked(xl); !slices.Equal(b, ruledOut) {
		t.Fatalf("XL blocks %v, want %v", b, ruledOut)
	}

	return lw
}

// TestARuleNotYetEnforcedFreezesItsBlocks leaves the blocks as they are while
// a rule waits for the sweep: a renamed authorization, a sweep turned on, and
// a rule edited while the printers cannot be read open nothing.
func TestARuleNotYetEnforcedFreezesItsBlocks(t *testing.T) {
	ctx := context.Background()

	t.Run("authorization renamed", func(t *testing.T) {
		lw := enforcedWorld(t)
		const renamed = "Multi Tool Printer User"
		lw.svc.cfg.PrinterRules = PrinterRules{{Printer: "XL", Authorization: renamed}}
		withdraws, writes := lw.blocks.withdraws, lw.blocks.writes

		lw.svc.KeepBlocks(ctx)

		if lw.blocks.withdraws != withdraws || lw.blocks.writes != writes || !slices.Equal(lw.blocks.blocked(xl), ruledOut) {
			t.Fatalf("waiting for the sweep, XL blocks %v (%d lifted, %d written)", lw.blocks.blocked(xl),
				lw.blocks.withdraws-withdraws, lw.blocks.writes-writes)
		}

		if got := text(lw.run("UADMIN", "status")); strings.Contains(got, "needs") {
			t.Errorf("status marks a rule that waits: %q", got)
		}

		// The pages list the new name; the forced full pass knows the holders.
		m := member("ABCD", "ABCD")
		m.Authorizations = append(m.Authorizations, renamed)
		lw.verifier.byCode["ABCD"] = m

		if res := lw.sweep(t, 2*time.Hour); !res.Full {
			t.Fatalf("an unrecorded authorization made no full pass: %+v", res)
		}

		if b := lw.blocks.blocked(xl); !slices.Equal(b, ruledOut) || lw.svc.NeedsOf(xl) != renamed {
			t.Errorf("after the pass XL blocks %v, needs %q", b, lw.svc.NeedsOf(xl))
		}
	})

	t.Run("sweep turned on", func(t *testing.T) {
		lw := newRuleWorld(t)
		lw.svc.cfg.Sweep.Interval = 0
		lw.svc.st.Members["ABCD"].Holds = map[string]*Hold{multi: {Since: start}}
		lw.svc.KeepBlocks(ctx)
		lw.svc.cfg.Sweep.Interval = 24 * time.Hour

		lw.svc.KeepBlocks(ctx)

		if b := lw.blocks.blocked(xl); !slices.Equal(b, ruledOut) {
			t.Errorf("with the sweep turned on, XL blocks %v", b)
		}
	})

	t.Run("rule edited without the fleet", func(t *testing.T) {
		lw := enforcedWorld(t)
		lw.svc.cfg.PrinterRules = PrinterRules{{Printer: "XL Multi", Authorization: multi}}
		lw.svc.cfg.Fleet = fakeFleet{err: errors.New("not ready")}

		lw.svc.KeepBlocks(ctx)

		if pb := lw.saved.Blocks[xl]; pb.Rule == nil || pb.Rule.Printer != "XL" || !slices.Equal(lw.blocks.blocked(xl), ruledOut) {
			t.Errorf("without the fleet the record became %+v, XL blocks %v", pb, lw.blocks.blocked(xl))
		}
	})

	t.Run("unlock waits", func(t *testing.T) {
		lw := enforcedWorld(t)
		lw.confirm(t, "UADMIN", "lock XL")
		lw.svc.cfg.PrinterRules = PrinterRules{{Printer: "XL", Authorization: "Something New"}}
		lw.svc.KeepBlocks(ctx) // what the restart a settings change causes does a minute in

		if got := lw.confirm(t, "UADMIN", "unlock XL"); !strings.Contains(got, "the unlock finishes then") {
			t.Errorf("the unlock said %q", got)
		}

		if l := lw.saved.Locks[xl]; l == nil || !l.Lifting || !slices.Equal(lw.blocks.blocked(xl), lockedOut) {
			t.Errorf("a waiting unlock left %+v, XL blocks %v", l, lw.blocks.blocked(xl))
		}
	})
}

// TestAPassThatReadNobodyOpensNoRule keeps the rule waiting when denhac
// could not be read, and tries again at the next look.
func TestAPassThatReadNobodyOpensNoRule(t *testing.T) {
	lw := newRuleWorld(t)
	lw.verifier.codeErr = errors.New("denhac is down")

	if res := lw.sweep(t, time.Hour); !res.Full || len(lw.svc.st.Sweep.Recorded) != 0 || len(lw.blocks.blocked(xl)) != 0 {
		t.Fatalf("a pass that read nobody: %+v, recorded %v, XL blocks %v", res, lw.svc.st.Sweep.Recorded, lw.blocks.blocked(xl))
	}

	lw.verifier.codeErr = nil

	if res := lw.sweep(t, 2*time.Hour); !res.Full || !slices.Equal(lw.blocks.blocked(xl), ruledOut) {
		t.Errorf("the next look: %+v, XL blocks %v", res, lw.blocks.blocked(xl))
	}
}

// TestAHandLiftKeepsTheReasonItWasLiftedFor files a block lifted by hand
// under the reason in force then, even when a lock or an unlock comes before
// the bot's next look.
func TestAHandLiftKeepsTheReasonItWasLiftedFor(t *testing.T) {
	t.Run("lifted for the rule, then locked", func(t *testing.T) {
		lw := enforcedWorld(t)
		delete(lw.blocks.on[xl], "x1") // the bot has not looked since

		lw.confirm(t, "UADMIN", "lock XL")

		if !lw.blocks.on[xl]["x1"] || lw.saved.Locks[xl].Allowed["x1"] != "" || lw.saved.Blocks[xl].Excepted["x1"] == "" {
			t.Fatalf("locked: XL blocks %v, lock allows %v, rule excepts %v",
				lw.blocks.blocked(xl), lw.saved.Locks[xl].Allowed, lw.saved.Blocks[xl].Excepted)
		}

		lw.confirm(t, "UADMIN", "unlock XL")

		if lw.blocks.on[xl]["x1"] {
			t.Errorf("after the unlock the rule's exception is gone: XL blocks %v", lw.blocks.blocked(xl))
		}
	})

	t.Run("lifted during the lock, then unlocked", func(t *testing.T) {
		lw := enforcedWorld(t)
		lw.confirm(t, "UADMIN", "lock XL")
		delete(lw.blocks.on[xl], "acct-EFGH") // the bot has not looked since

		lw.confirm(t, "UADMIN", "unlock XL")

		if !lw.blocks.on[xl]["acct-EFGH"] || lw.saved.Blocks[xl].Excepted["acct-EFGH"] != "" {
			t.Errorf("the lock's exception outlived the lock: XL blocks %v, rule excepts %v",
				lw.blocks.blocked(xl), lw.saved.Blocks[xl].Excepted)
		}
	})
}

// TestAWriteThatFailsAfterLandingIsTakenIn keeps a failed write under
// writing, so the next look takes it for the bot's own, and removing the rule
// lifts it.
func TestAWriteThatFailsAfterLandingIsTakenIn(t *testing.T) {
	lw := newRuleWorld(t)
	lw.blocks.landsThenFails = map[string]bool{"x1": true}
	lw.sweep(t, time.Hour)

	if pb := lw.svc.st.Blocks[xl]; pb.Blocked["x1"] != "" || pb.Writing["x1"] != "drift" {
		t.Fatalf("after a failed write: %+v", pb)
	}

	lw.blocks.landsThenFails = nil
	lw.svc.KeepBlocks(context.Background())

	if pb := lw.svc.st.Blocks[xl]; pb.Blocked["x1"] != "drift" || len(pb.Writing) != 0 {
		t.Fatalf("the next look did not take it in: %+v", pb)
	}

	lw.svc.cfg.PrinterRules = nil
	lw.svc.KeepBlocks(context.Background())

	if b := lw.blocks.blocked(xl); len(b) != 0 {
		t.Errorf("with no rule XL blocks %v", b)
	}
}

// TestNoChangesHoldsBackALostAuthorization keeps an authorization a member
// lost while sweep_max_changes is 0, and reports it held.
func TestNoChangesHoldsBackALostAuthorization(t *testing.T) {
	lw := enforcedWorld(t)
	lw.svc.cfg.Sweep.MaxChanges = 0
	lw.qualifies("ABCD") // the page no longer lists it

	lw.sweep(t, 25*time.Hour)

	if res := lw.sweep(t, 45*time.Hour); res.Lost != 0 || res.Held != 1 || !holds(lw.svc.st.Members["ABCD"]) || lw.blocks.on[xl]["acct-ABCD"] {
		t.Errorf("with sweep_max_changes 0: %+v, XL blocks %v", res, lw.blocks.blocked(xl))
	}
}

// TestTwoHoldersLosingAtOnceIsARename takes the authorization from neither of
// two holders whose pages both stop listing it in one pass.
func TestTwoHoldersLosingAtOnceIsARename(t *testing.T) {
	w := newWorld(t)
	w.withRules()

	for _, code := range []string{"AAAA", "BBBB"} {
		w.held(code, RoleOperator).Holds = map[string]*Hold{multi: {Since: start}}
	}

	w.qualifies("AAAA", "BBBB")

	if res := w.sweep(t, time.Hour); !strings.Contains(res.Problem, "its name may have changed") {
		t.Errorf("two holders losing it at once: %+v", res)
	}
}

// TestRulesAreKeptDailyAndLocksOften leaves a printer with a rule alone at the
// lock tick, and reads nothing when there is nothing to keep.
func TestRulesAreKeptDailyAndLocksOften(t *testing.T) {
	ctx := context.Background()
	lw := enforcedWorld(t)

	reads := 0
	lw.svc.cfg.Fleet = countingFleet{fakeFleet: fakeFleet{printers: []Printer{{ID: blue, Name: "MK4S Blue"}, {ID: xl, Name: "XL"}}}, reads: &reads}
	lists := lw.accounts.lists

	lw.svc.KeepLocked(ctx)

	if reads != 0 || lw.accounts.lists != lists {
		t.Errorf("with no lock the tick read the fleet %d times and the accounts %d", reads, lw.accounts.lists-lists)
	}

	// A new operator made by hand: the tick blocks it on the locked printer,
	// and leaves the printer with a rule alone until the daily look.
	lw.confirm(t, "UADMIN", "lock MK4S Blue")
	lw.accounts.list = append(lw.accounts.list, Account{ID: "x3", Username: "another", Role: RoleOperator})
	lists = lw.accounts.lists
	lw.svc.KeepLocked(ctx)

	if reads != 0 || lw.accounts.lists != lists+1 || !lw.blocks.on[blue]["x3"] || lw.blocks.on[xl]["x3"] {
		t.Errorf("with a lock the tick read the fleet %d times and the accounts %d; blue blocks %v, XL %v",
			reads, lw.accounts.lists-lists, lw.blocks.blocked(blue), lw.blocks.blocked(xl))
	}

	lw.svc.KeepBlocks(ctx)

	if !lw.blocks.on[xl]["x3"] {
		t.Errorf("the daily look did not block x3 on XL: %v", lw.blocks.blocked(xl))
	}

	// A rule no printer matches, and nothing else: no account list is read.
	lw2 := newRuleWorld(t)
	lw2.svc.cfg.PrinterRules = PrinterRules{{Printer: "Prusa XL", Authorization: multi}}
	lists = lw2.accounts.lists
	lw2.svc.KeepBlocks(ctx)

	if lw2.accounts.lists != lists {
		t.Errorf("with nothing to keep, the accounts were read %d times", lw2.accounts.lists-lists)
	}
}

// TestARuleNoPrinterMatchesIsWarnedOnce warns once, names the printers with
// a similar name, and warns again when the printers change.
func TestARuleNoPrinterMatchesIsWarnedOnce(t *testing.T) {
	ctx := context.Background()
	lw := newRuleWorld(t)
	lw.svc.cfg.PrinterRules = PrinterRules{{Printer: "Prusa XL", Authorization: multi}}

	var log bytes.Buffer
	lw.svc.log = slog.New(slog.NewTextHandler(&log, nil))

	lw.svc.KeepBlocks(ctx)
	lw.svc.KeepBlocks(ctx)

	if n := strings.Count(log.String(), "no printer on the server matches a rule"); n != 1 || !strings.Contains(log.String(), "similar=XL") {
		t.Fatalf("warned %d times:\n%s", n, log.String())
	}

	lw.svc.cfg.Fleet = fakeFleet{printers: []Printer{{ID: blue, Name: "MK4S Blue"}, {ID: xl, Name: "XL"}, {ID: "P3", Name: "XL 2"}}}
	lw.svc.KeepBlocks(ctx)

	if n := strings.Count(log.String(), "no printer on the server matches a rule"); n != 2 {
		t.Errorf("after the printers changed, warned %d times", n)
	}

	if line := RulesLine(lw.svc.Rules(), []Printer{{ID: xl, Name: "XL"}}); !strings.Contains(line, "similar: XL") {
		t.Errorf("bot says %q", line)
	}
}
