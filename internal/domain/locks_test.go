package domain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeBlocks is the server's blocks on single printers. Like
// internal/serverhttp, it refuses an account that holds admin and the bot's own.
type fakeBlocks struct {
	on        map[string]map[string]bool // printer → account ids
	writes    int
	withdraws int
	err       error
	// landsThenFails are accounts whose block reaches the server and whose
	// call fails all the same, as one cut off by a timeout.
	landsThenFails map[string]bool
}

func (f *fakeBlocks) Blocked(_ context.Context, printer string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}

	return slices.Sorted(maps.Keys(f.on[printer])), nil
}

func (f *fakeBlocks) Block(_ context.Context, printer string, a Account) (bool, error) {
	switch {
	case a.Role == RoleAdmin || a.Username == "slackbot":
		return false, ErrAdminAccount
	case f.err != nil:
		return false, f.err
	case f.on[printer][a.ID]:
		return false, nil
	}

	if f.on[printer] == nil {
		f.on[printer] = map[string]bool{}
	}

	f.on[printer][a.ID] = true
	f.writes++

	if f.landsThenFails[a.ID] {
		return false, errors.New("the call timed out")
	}

	return true, nil
}

func (f *fakeBlocks) Unblock(_ context.Context, printer, id string) error {
	if f.err != nil {
		return f.err
	}

	delete(f.on[printer], id)
	f.withdraws++

	return nil
}

func (f *fakeBlocks) blocked(printer string) []string { return slices.Sorted(maps.Keys(f.on[printer])) }

// lockWorld is adminWorld with two printers, a bot, a lapsed member (EFGH), an
// operator account the bot does not look after (x1) and a display's viewer
// account (disp). A lock blocks the three accounts that are not admins and not
// a viewer the bot does not look after.
type lockWorld struct {
	*world
	blocks *fakeBlocks
	chat   *fakeChat
	bot    *Bot
}

const (
	blue = "P1"
	xl   = "P2"
)

func newLockWorld(t *testing.T) *lockWorld {
	t.Helper()

	w := adminWorld(t)
	w.held("EFGH", RoleViewer).Lapsed = start
	w.accounts.list = append(w.accounts.list,
		Account{ID: "x1", Username: "drift", Role: RoleOperator},
		Account{ID: "disp", Username: "display", Role: RoleViewer})

	lw := &lockWorld{world: w, blocks: &fakeBlocks{on: map[string]map[string]bool{}}, chat: &fakeChat{}}
	w.svc.cfg.Blocks = lw.blocks

	fleet := fakeFleet{printers: []Printer{
		{ID: blue, Name: "MK4S Blue", Connected: true, State: "PRINTING"},
		{ID: xl, Name: "XL", Connected: true, State: "IDLE"},
	}}
	lw.bot = NewBot(BotConfig{
		Fleet: fleet, Chat: lw.chat, StatusChannel: bots, Accounts: w.svc,
		Health: func() Health { return Health{} }, Now: func() time.Time { return w.clock },
	})

	return lw
}

var lockedOut = []string{"acct-ABCD", "acct-EFGH", "x1"}

// run types a command as a user and answers what it said.
func (lw *lockWorld) run(user, text string) Message {
	return askWith(lw.bot, Request{User: user, Channel: "C0OTHER", Text: text}, &fakeUI{openErr: errors.New("no trigger")})
}

// confirm types a command and clicks its one button, and answers what the
// click said.
func (lw *lockWorld) confirm(t *testing.T, user, text string) string {
	t.Helper()

	msg := lw.run(user, text)
	if len(msg.Buttons) != 1 {
		t.Fatalf("%q answered no button: %+v", text, msg)
	}

	ui := &fakeUI{}
	lw.bot.Interact(context.Background(), Interaction{User: user, Action: msg.Buttons[0].Action, Value: msg.Buttons[0].Value}, ui)

	return said(ui)
}

// TestLockAndUnlock locks a printer by name with a reason, blocking every
// account that could use it and no admin, tells #bots, and unlocks it again.
func TestLockAndUnlock(t *testing.T) {
	lw := newLockWorld(t)

	ask := lw.run("UADMIN", "lock mk4s blue intro class")
	if len(ask.Buttons) != 1 || !ask.Buttons[0].Danger || !strings.Contains(text(ask), "Lock MK4S Blue (intro class)?") ||
		!strings.Contains(text(ask), "printing now; that print goes on") {
		t.Fatalf("lock asked %+v", ask)
	}

	if len(lw.blocks.blocked(blue)) != 0 {
		t.Fatal("blocks were written before the click")
	}

	got := lw.confirm(t, "UADMIN", "lock MK4S Blue intro class")
	if !strings.Contains(got, "MK4S Blue is locked") || !strings.Contains(got, "3 accounts blocked") {
		t.Errorf("the click said %q", got)
	}

	if b := lw.blocks.blocked(blue); !slices.Equal(b, lockedOut) {
		t.Errorf("blocked %v, want %v", b, lockedOut)
	}

	if len(lw.blocks.blocked(xl)) != 0 {
		t.Errorf("the other printer was blocked too: %v", lw.blocks.blocked(xl))
	}

	l := lw.saved.Locks[blue]
	if l == nil || l.Reason != "intro class" || l.By != "UADMIN" || l.ByName != "Boss" || len(lw.saved.Blocks[blue].Blocked) != 3 {
		t.Fatalf("saved %+v, blocks %+v", l, lw.saved.Blocks[blue])
	}

	if len(lw.chat.posts) != 1 || !strings.Contains(text(lw.chat.posts[0]), "🔒 MK4S Blue is locked: intro class") ||
		lw.chat.posts[0].Byline == nil || lw.chat.posts[0].Byline.Who.Chat != "UADMIN" {
		t.Errorf("#bots was told %+v", lw.chat.posts)
	}

	if status := text(lw.bot.statusOf(context.Background(), []Printer{{ID: blue, Name: "MK4S Blue", Connected: true, State: "PRINTING"}})); !strings.Contains(status, "Locked for admins: intro class") {
		t.Errorf("status said %q", status)
	}

	if again := text(lw.run("UADMIN", "lock MK4S Blue")); !strings.Contains(again, "locked already, by Boss") {
		t.Errorf("a second lock said %q", again)
	}

	if got := lw.confirm(t, "UADMIN", "unlock mk4s"); !strings.Contains(got, "MK4S Blue is unlocked") {
		t.Errorf("unlock said %q", got)
	}

	if b := lw.blocks.blocked(blue); len(b) != 0 {
		t.Errorf("still blocked after the unlock: %v", b)
	}

	if _, ok := lw.saved.Locks[blue]; ok {
		t.Error("the lock is still recorded")
	}

	if pb, ok := lw.saved.Blocks[blue]; ok {
		t.Errorf("the printer's blocks are still recorded: %+v", pb)
	}

	if len(lw.chat.posts) != 2 || !strings.Contains(text(lw.chat.posts[1]), "🔓 MK4S Blue is unlocked") {
		t.Errorf("#bots was told %+v", lw.chat.posts)
	}

	if got := text(lw.run("UADMIN", "unlock XL")); !strings.Contains(got, "No printer is locked") {
		t.Errorf("unlocking an unlocked printer said %q", got)
	}
}

// TestUnlockLeavesBlocksWrittenByHand withdraws only the blocks the bot
// wrote: one an admin wrote before the lock outlives it.
func TestUnlockLeavesBlocksWrittenByHand(t *testing.T) {
	lw := newLockWorld(t)
	lw.blocks.on[blue] = map[string]bool{"x1": true}

	lw.confirm(t, "UADMIN", "lock MK4S Blue")

	if b := lw.saved.Blocks[blue].Blocked; len(b) != 2 || b["x1"] != "" {
		t.Fatalf("the bot took a block written by hand for its own: %+v", b)
	}

	lw.confirm(t, "UADMIN", "unlock MK4S Blue")

	if b := lw.blocks.blocked(blue); !slices.Equal(b, []string{"x1"}) {
		t.Errorf("after the unlock the printer blocks %v, want the hand-written x1 alone", b)
	}
}

// TestALockKeepsInStepWithTheAccounts blocks an account made while the
// printer is locked, lets through one made an admin, blocks it again when
// admin is taken back, and withdraws the block of a deleted account.
func TestALockKeepsInStepWithTheAccounts(t *testing.T) {
	lw := newLockWorld(t)
	lw.confirm(t, "UADMIN", "lock MK4S Blue")

	// A signup while locked is blocked at once, before the next look.
	lw.verifier.bySlack["U3"] = member("IJKL", "New Person")
	lw.svc.Signup(context.Background(), Request{User: "U3"}, &fakeUI{})

	rec := lw.saved.Members["IJKL"]
	if rec == nil || !lw.blocks.on[blue][rec.AccountID] {
		t.Fatalf("a member who signed up while the printer is locked is not blocked: %+v, %v", rec, lw.blocks.blocked(blue))
	}

	// Made an admin: let through. Admin taken back: blocked again.
	if got := lw.elevate("UADMIN", "abcd"); !strings.Contains(got, "is an admin now") {
		t.Fatalf("admin said %q", got)
	}

	if lw.blocks.on[blue]["acct-ABCD"] {
		t.Error("an account made an admin is still blocked")
	}

	lw.unadmin("UADMIN", "abcd")

	if !lw.blocks.on[blue]["acct-ABCD"] {
		t.Error("an account no longer an admin is not blocked")
	}

	// Changes made by hand on the server reach the lock at the next look.
	lw.accounts.list = append(lw.accounts.list, Account{ID: "x2", Username: "byhand", Role: RoleOperator})
	lw.accounts.list = slices.DeleteFunc(lw.accounts.list, func(a Account) bool { return a.ID == "x1" })
	lw.svc.KeepBlocks(context.Background())

	if b := lw.blocks.on[blue]; !b["x2"] || b["x1"] {
		t.Errorf("after the look the printer blocks %v: want x2, and x1's block withdrawn", lw.blocks.blocked(blue))
	}

	if b := lw.saved.Blocks[blue].Blocked; b["x1"] != "" || b["x2"] != "byhand" {
		t.Errorf("the printer's record holds %v", b)
	}
}

// TestABlockLiftedByHandIsWrittenAgain keeps a locked printer for admins alone,
// whether an admin lifted one block on the server or the server lost them all.
func TestABlockLiftedByHandIsWrittenAgain(t *testing.T) {
	lw := newLockWorld(t)
	lw.confirm(t, "UADMIN", "lock MK4S Blue")

	delete(lw.blocks.on[blue], "acct-ABCD")
	lw.svc.KeepLocked(context.Background())

	if b := lw.blocks.blocked(blue); !slices.Equal(b, lockedOut) {
		t.Errorf("after one was lifted by hand the printer blocks %v, want %v", b, lockedOut)
	}

	lw.blocks.on[blue] = map[string]bool{}
	lw.svc.KeepLocked(context.Background())

	if b := lw.blocks.blocked(blue); !slices.Equal(b, lockedOut) {
		t.Errorf("after the server lost every block it blocks %v, want %v", b, lockedOut)
	}

	lw.confirm(t, "UADMIN", "unlock MK4S Blue")

	if b := lw.blocks.blocked(blue); len(b) != 0 {
		t.Errorf("after the unlock the printer blocks %v", b)
	}
}

// slowBlocks is a server that holds every read until released.
type slowBlocks struct {
	*fakeBlocks
	asked, release chan struct{}
}

func (s slowBlocks) Blocked(ctx context.Context, printer string) ([]string, error) {
	s.asked <- struct{}{}
	<-s.release

	return s.fakeBlocks.Blocked(ctx, printer)
}

// TestReadersDoNotWaitForALock opens the menu, shows the locks and names a
// person while the bot is still waiting for the server over a lock.
func TestReadersDoNotWaitForALock(t *testing.T) {
	lw := newLockWorld(t)
	lw.confirm(t, "UADMIN", "lock MK4S Blue")

	slow := slowBlocks{lw.blocks, make(chan struct{}), make(chan struct{})}
	lw.svc.cfg.Blocks = slow
	kept := make(chan struct{})

	go func() {
		lw.svc.KeepLocked(context.Background())
		close(kept)
	}()

	<-slow.asked // the writer's lock is held from here until the release

	read := make(chan string, 1)

	go func() {
		ui := &fakeUI{}
		lw.bot.Handle(context.Background(), Request{User: "UADMIN", Text: ""}, ui)
		_, locked := lw.svc.LockOf(blue)
		who, _ := lw.svc.PersonOf("acct-ABCD")
		read <- fmt.Sprintf("%d windows, locked %v, %s", len(ui.modals), locked, who.Chat)
	}()

	select {
	case got := <-read:
		if want := "1 windows, locked true, U-ABCD"; got != want {
			t.Errorf("read %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Error("a reader waited for the writer's lock")
	}

	close(slow.release)
	<-kept
}

// TestALockFinishesWhatACrashCutShort writes the blocks a crash left recorded
// and not written, and finishes an unlock.
func TestALockFinishesWhatACrashCutShort(t *testing.T) {
	lw := newLockWorld(t)

	// Recorded before the crash, and only one of the two written.
	lw.svc.st.Locks[blue] = &Lock{Name: "MK4S Blue", By: "UADMIN", At: start}
	lw.svc.st.Blocks[blue] = &PrinterBlocks{Blocked: map[string]string{"x1": "drift", "acct-ABCD": "abcd"}}
	lw.blocks.on[blue] = map[string]bool{"x1": true}

	lw.svc.KeepBlocks(context.Background())

	l, pb := lw.saved.Locks[blue], lw.saved.Blocks[blue]
	if pb.Blocked["x1"] != "drift" || !slices.Equal(lw.blocks.blocked(blue), lockedOut) {
		t.Fatalf("after the look: %+v, the printer blocks %v", pb, lw.blocks.blocked(blue))
	}

	// An unlock cut short.
	l.Lifting = true
	lw.svc.KeepBlocks(context.Background())

	if _, ok := lw.saved.Locks[blue]; ok || len(lw.blocks.blocked(blue)) != 0 {
		t.Errorf("the unlock was not finished: %+v, %v", lw.saved.Locks[blue], lw.blocks.blocked(blue))
	}
}

// TestLockFailures keeps the lock when the server or the account list fails,
// and writes the blocks at a later look.
func TestLockFailures(t *testing.T) {
	lw := newLockWorld(t)
	lw.blocks.err = errors.New("server down")

	if got := lw.confirm(t, "UADMIN", "lock MK4S Blue"); !strings.Contains(got, "could not block every account") {
		t.Errorf("a failed lock said %q", got)
	}

	if lw.saved.Locks[blue] == nil {
		t.Fatal("a lock that could not be written yet is not recorded")
	}

	lw.blocks.err = nil
	lw.svc.KeepBlocks(context.Background())

	if b := lw.blocks.blocked(blue); !slices.Equal(b, lockedOut) {
		t.Errorf("the next look blocked %v", b)
	}

	// A list without the bot's own account is not trusted: no block goes.
	lw.accounts.list = slices.DeleteFunc(lw.accounts.list, func(a Account) bool { return a.Username == "slackbot" })
	lw.svc.KeepBlocks(context.Background())

	if b := lw.blocks.blocked(blue); !slices.Equal(b, lockedOut) {
		t.Errorf("an untrusted account list changed the blocks: %v", b)
	}

	// An unlock that fails keeps the record, and a later look finishes it.
	lw.accounts.list = append(lw.accounts.list, Account{ID: "bot", Username: "slackbot", Role: RoleAdmin})
	lw.blocks.err = errors.New("server down")

	if got := lw.confirm(t, "UADMIN", "unlock MK4S Blue"); !strings.Contains(got, "could not lift every block") {
		t.Errorf("a failed unlock said %q", got)
	}

	if l := lw.saved.Locks[blue]; l == nil || !l.Lifting {
		t.Fatalf("a failed unlock left %+v", l)
	}

	lw.blocks.err = nil
	lw.svc.KeepBlocks(context.Background())

	if _, ok := lw.saved.Locks[blue]; ok || len(lw.blocks.blocked(blue)) != 0 {
		t.Errorf("the next look did not finish the unlock: %v", lw.blocks.blocked(blue))
	}
}

// TestLockIsForAdmins refuses a member, and a click by anyone but the admin
// who asked.
func TestLockIsForAdmins(t *testing.T) {
	lw := newLockWorld(t)

	if got := text(lw.run("U-ABCD", "lock MK4S Blue")); !strings.Contains(got, "admin account linked first") {
		t.Errorf("a member's lock said %q", got)
	}

	msg := lw.run("UADMIN", "lock MK4S Blue")
	ui := &fakeUI{}
	lw.bot.Interact(context.Background(), Interaction{User: "U-ABCD", Action: "lock-confirm", Value: msg.Buttons[0].Value}, ui)

	if !strings.Contains(said(ui), "expired") || len(lw.blocks.blocked(blue)) != 0 {
		t.Errorf("another user's click said %q and blocked %v", said(ui), lw.blocks.blocked(blue))
	}

	// The admin's own confirmation was spent by that click.
	lw.bot.Interact(context.Background(), Interaction{User: "UADMIN", Action: "lock-confirm", Value: msg.Buttons[0].Value}, ui)

	if len(lw.blocks.blocked(blue)) != 0 {
		t.Error("a spent confirmation locked the printer")
	}

	if got := text(lw.run("UADMIN", "lock Nope")); !strings.Contains(got, `There is no printer "Nope"`) {
		t.Errorf("an unknown printer said %q", got)
	}

	lw.svc.cfg.Blocks = nil

	if got := text(lw.run("UADMIN", "lock MK4S Blue")); !strings.Contains(got, "Locking is off") {
		t.Errorf("with no Blocks, lock said %q", got)
	}
}

// TestLockAndUnlockWindows are what the admin menu runs: a box for each
// printer to lock, and one for each locked printer to unlock.
func TestLockAndUnlockWindows(t *testing.T) {
	lw := newLockWorld(t)

	ui := &fakeUI{}
	lw.bot.Handle(context.Background(), Request{User: "UADMIN", Channel: "C0OTHER", Text: "lock"}, ui)

	win := ui.last()
	if win.Callback != lockPick || len(win.Inputs) != 2 || len(win.Inputs[0].Choices) != 2 || win.Submit != "Lock" {
		t.Fatalf("lock opened %+v", win)
	}

	submit := Interaction{User: "UADMIN", Callback: lockPick, ModalID: "V1",
		Picked: map[string][]string{"printers": {blue, xl}}, Inputs: map[string]string{"reason": "  nozzle   swap "}}
	done := &fakeUI{}
	lw.bot.Interact(context.Background(), submit, done)

	if got := linesOf(done.last()); !strings.Contains(got, "MK4S Blue is locked") || !strings.Contains(got, "XL is locked") {
		t.Errorf("the window said %q", got)
	}

	if l := lw.saved.Locks[xl]; l == nil || l.Reason != "nozzle swap" || len(lw.chat.posts) != 2 {
		t.Errorf("saved %+v, posted %d", l, len(lw.chat.posts))
	}

	// Every printer locked: the window lists them and asks nothing.
	ui = &fakeUI{}
	lw.bot.Handle(context.Background(), Request{User: "UADMIN", Text: "lock"}, ui)

	if win := ui.last(); win.Callback != "" || len(win.Fields) != 2 || !strings.Contains(linesOf(win), "Every printer is locked") {
		t.Errorf("with every printer locked, lock opened %+v", win)
	}

	ui = &fakeUI{}
	lw.bot.Handle(context.Background(), Request{User: "UADMIN", Text: "unlock"}, ui)

	win = ui.last()
	if win.Callback != unlockPick || len(win.Inputs[0].Choices) != 2 || !strings.Contains(win.Inputs[0].Choices[0].Detail, "by Boss") {
		t.Fatalf("unlock opened %+v", win)
	}

	done = &fakeUI{}
	lw.bot.Interact(context.Background(), Interaction{User: "UADMIN", Callback: unlockPick, ModalID: "V1",
		Picked: map[string][]string{"printers": {xl}}}, done)

	if _, ok := lw.saved.Locks[xl]; ok || lw.saved.Locks[blue] == nil || len(lw.blocks.blocked(xl)) != 0 {
		t.Errorf("unlocking XL left locks %v and XL blocks %v", lw.saved.Locks, lw.blocks.blocked(xl))
	}

	// With no window, lock lists the locks.
	if got := text(lw.run("UADMIN", "lock")); !strings.Contains(got, "MK4S Blue: by Boss") {
		t.Errorf("lock with no window said %q", got)
	}
}

// TestTheSweepDoesNotReportTheBotsOwnBlocks leaves the blocks a lock wrote
// out of its report of grants written by hand.
func TestTheSweepDoesNotReportTheBotsOwnBlocks(t *testing.T) {
	lw := newLockWorld(t)
	lw.qualifies("EFGH")
	lw.confirm(t, "UADMIN", "lock MK4S Blue")

	lw.accounts.grants = map[string][]string{
		"acct-ABCD": {"blocked on device:" + blue},
		"acct-EFGH": {"blocked on device:" + blue, "operator on device:" + xl},
	}

	var log bytes.Buffer
	lw.svc.log = slog.New(slog.NewTextHandler(&log, nil))
	lw.sweep(t, 25*time.Hour)

	got := log.String()
	if strings.Contains(got, "member=abcd grants") {
		t.Errorf("the sweep reported the bot's own block:\n%s", got)
	}

	if !strings.Contains(got, `member=efgh grants="operator on device:`+xl+`"`) {
		t.Errorf("the sweep did not report a grant written by hand:\n%s", got)
	}
}

func TestPickLeading(t *testing.T) {
	printers := []Printer{{ID: "p1", Name: "MK4S Blue"}, {ID: "p2", Name: "MK4S Red"}, {ID: "p3", Name: "XL"}}

	cases := []struct {
		args       []string
		want, rest string
		ok         bool
	}{
		{[]string{"MK4S", "Blue"}, "p1", "", true},
		{[]string{"mk4s", "blue", "intro", "class"}, "p1", "intro class", true},
		{[]string{"XL", "nozzle"}, "p3", "nozzle", true},
		{[]string{"x", "nozzle"}, "p3", "nozzle", true},
		{[]string{"p2"}, "p2", "", true},
		{[]string{"MK4S", "class"}, "", "", false}, // MK4S starts two names
	}

	for _, c := range cases {
		p, rest, _, ok := pickLeading(printers, c.args)
		if ok != c.ok || (ok && (p.ID != c.want || strings.Join(rest, " ") != c.rest)) {
			t.Errorf("%v: got %s %v %v", c.args, p.ID, rest, ok)
		}
	}
}

// TestLockFromTheAdminMenu is the way the user asked for: the admin page of the
// menu, lock, tick a printer, then unlock it the same way. Each answer replaces
// the menu's window.
func TestLockFromTheAdminMenu(t *testing.T) {
	lw := newLockWorld(t)
	ctx := context.Background()
	ui := &fakeUI{}

	lw.bot.Handle(ctx, Request{User: "UADMIN", Channel: bots}, ui)
	lw.bot.Interact(ctx, Interaction{User: "UADMIN", Callback: menuPick, ModalID: "V1", Meta: bots,
		Picked: map[string][]string{"command": {menuAdmins}}}, ui)

	if got := values(ui.last()); !slices.Contains(got, "lock") || !slices.Contains(got, "unlock") {
		t.Fatalf("the admin page lists %v", got)
	}

	lw.bot.Interact(ctx, Interaction{User: "UADMIN", Callback: menuPick, ModalID: "V1", Meta: bots,
		Picked: map[string][]string{"command": {"lock"}}}, ui)

	if win := ui.last(); win.Callback != lockPick || len(ui.said) != 0 {
		t.Fatalf("picking lock showed %+v and said %+v", win, ui.said)
	}

	lw.bot.Interact(ctx, Interaction{User: "UADMIN", Callback: lockPick, ModalID: "V1",
		Picked: map[string][]string{"printers": {xl}}}, ui)

	if !strings.Contains(linesOf(ui.last()), "XL is locked") || !slices.Equal(lw.blocks.blocked(xl), lockedOut) {
		t.Fatalf("the window said %q, XL blocks %v", linesOf(ui.last()), lw.blocks.blocked(xl))
	}

	lw.bot.Interact(ctx, Interaction{User: "UADMIN", Callback: menuPick, ModalID: "V1", Meta: bots,
		Picked: map[string][]string{"command": {"unlock"}}}, ui)
	lw.bot.Interact(ctx, Interaction{User: "UADMIN", Callback: unlockPick, ModalID: "V1",
		Picked: map[string][]string{"printers": {xl}}}, ui)

	if !strings.Contains(linesOf(ui.last()), "XL is unlocked") || len(lw.blocks.blocked(xl)) != 0 {
		t.Errorf("the window said %q, XL blocks %v", linesOf(ui.last()), lw.blocks.blocked(xl))
	}
}

// TestTheLockWindowsRefuseAMember answer a member in the window, with nothing
// to tick, and a submit forged by one changes nothing.
func TestTheLockWindowsRefuseAMember(t *testing.T) {
	lw := newLockWorld(t)

	for _, cmd := range []string{"lock", "unlock"} {
		ui := &fakeUI{}
		lw.bot.Handle(context.Background(), Request{User: "U-ABCD", Text: cmd}, ui)

		if win := ui.last(); win.Callback != "" || !strings.Contains(linesOf(win), "admin account linked first") {
			t.Errorf("%s alone showed a member %+v", cmd, win)
		}
	}

	ui := &fakeUI{}
	lw.bot.Interact(context.Background(), Interaction{User: "U-ABCD", Callback: lockPick, ModalID: "V1",
		Picked: map[string][]string{"printers": {blue}}}, ui)

	if len(lw.blocks.blocked(blue)) != 0 || !strings.Contains(linesOf(ui.last()), "admin account linked first") {
		t.Errorf("a member's submit blocked %v and said %q", lw.blocks.blocked(blue), linesOf(ui.last()))
	}
}
