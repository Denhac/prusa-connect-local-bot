package domain

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

// fakeRunning is the server's list of the files on their way. meanwhile, when
// set, happens between the server making the list and the trail reading it.
type fakeRunning struct {
	list      []Transfer
	err       error
	meanwhile func()
	reads     int
}

func (r *fakeRunning) Running(context.Context) ([]Transfer, error) {
	r.reads++
	list, happens := r.list, r.meanwhile
	r.meanwhile = nil

	if happens != nil {
		happens()
	}

	return list, r.err
}

// records is the server's record of each instruction.
type records map[string]Instruction

func (r records) Instruction(ctx context.Context, id string) (Instruction, error) {
	switch id {
	case "broken":
		return Instruction{}, errors.New("the server answered 500")
	case "slow":
		<-ctx.Done()

		return Instruction{}, ctx.Err()
	}

	return r[id], nil
}

// trailWorld is a trail over accounts m1 (Slack user U1), m2 (U2) and hand1,
// which the bot links to nobody. Printers are "a" and "b".
type trailWorld struct {
	*Trail
	t       *testing.T
	clock   time.Time
	server  *fakeRunning
	records records
}

func newTrail(t *testing.T) *trailWorld {
	t.Helper()

	w := newWorld(t)
	w.accounts.list = append(w.accounts.list, Account{ID: "hand1", Username: "byhand", Role: RoleOperator})
	w.svc.st.Members["ABCD"] = &MemberRecord{Slack: "U1", AccountID: "m1", Username: "one"}
	w.svc.st.Members["EFGH"] = &MemberRecord{Slack: "U2", AccountID: "m2", Username: "two"}
	w.svc.publish()

	tw := &trailWorld{t: t, clock: start, server: &fakeRunning{}, records: records{}}
	tw.Trail = NewTrail(TrailConfig{
		Senders: tw.records, Transfers: tw.server, People: People{Members: w.svc, Accounts: w.accounts},
		Now: func() time.Time { return tw.clock }, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	return tw
}

func (w *trailWorld) note(ev Event) bool {
	w.clock = w.clock.Add(time.Second)
	ev.At = w.clock

	return w.Note(ev)
}

func transfer(id, device, file, account string) Transfer {
	return Transfer{ID: id, Device: device, Place: PlaceOf(file), By: account}
}

func (w *trailWorld) began(tr Transfer) bool {
	return w.note(Event{Kind: EventTransferBegan, Device: tr.Device, Transfer: tr})
}

func (w *trailWorld) landed(id, device string, whole bool) {
	w.note(Event{Kind: EventTransferSettled, Device: device, Transfer: Transfer{ID: id, Device: device, Landed: whole}})
}

func (w *trailWorld) read(want string) {
	w.t.Helper()

	if err := w.ReadRunning(context.Background(), want); err != nil {
		w.t.Fatal(err)
	}
}

// send is a file sent to a printer by an account, whole.
func (w *trailWorld) send(id, device, file, account string) {
	w.t.Helper()

	tr := transfer(id, device, file, account)
	if !w.began(tr) {
		w.t.Fatal("a transfer that began asks for nothing")
	}

	w.server.list = []Transfer{tr}
	w.read(id)
	w.server.list = nil
	w.landed(id, device, true)
}

// ask is an account telling the server to print a file.
func (w *trailWorld) ask(command, device, file, account string) {
	at := PlaceOf(file)
	w.note(Event{Kind: EventPrintAsked, Device: device, Job: Job{CommandID: command, File: at.Name, Folder: at.Folder}})
	w.records[command] = Instruction{Account: account, Requested: w.clock}
}

func (w *trailWorld) ended(device, file, outcome string) {
	at := PlaceOf(file)
	w.note(Event{Kind: EventJobSettled, Device: device, Job: Job{
		File: at.Name, Folder: at.Folder, Outcome: outcome, Ended: w.clock,
	}})
}

// want checks who a print that starts now names, as "credit user", or "" for
// nobody.
func (w *trailWorld) want(what, device, file, command, want string) {
	w.t.Helper()
	w.wantKnown(w.Known(device), what, file, command, want)
}

func (w *trailWorld) wantKnown(known *Known, what, file, command, want string) {
	w.t.Helper()

	at := PlaceOf(file)

	who, credit, err := w.Who(context.Background(), known, Job{
		File: at.Name, Folder: at.Folder, CommandID: command, Started: w.clock,
	})
	if err != nil {
		w.t.Errorf("%s: %v", what, err)
	}

	got := ""

	if who != nil {
		if credit == CreditStarted {
			credit = "started"
		}

		got = string(credit) + " " + who.Chat + who.Name
	}

	if got != want {
		w.t.Errorf("%s names %q, want %q", what, got, want)
	}
}

const bracket = "usb/bracket.bgcode"

// TestTrailFilamentChange is what the trail is for: a member sends a file and
// prints it, backs out at the printer's filament question, changes the
// filament, and starts the file from the screen. The server makes that a
// second print, with no instruction.
func TestTrailFilamentChange(t *testing.T) {
	w := newTrail(t)
	w.send("t1", "a", bracket, "m1")
	w.ask("c1", "a", bracket, "m1")
	w.want("the first start", "a", "/"+bracket, "c1", "started U1one")
	w.ended("a", "/"+bracket, OutcomeCancelled)
	w.want("the start from the screen", "a", "/"+bracket, "", "uploaded U1one")

	w.want("another case", "a", "/usb/BRACKET.BGCODE", "", "uploaded U1one")
	w.want("another printer", "b", bracket, "", "")
	w.want("another file", "a", "usb/hook.bgcode", "", "")
	w.want("a file nobody is sure of", "a", "", "", "")

	sent := w.clock.Add(-4 * time.Second) // began, landed, asked and ended are a second each
	w.clock = sent.Add(trailFor)
	w.want("a day later", "a", bracket, "", "uploaded U1one")
	w.clock = w.clock.Add(4 * time.Second) // past the request too, which came after
	w.want("over a day later", "a", bracket, "", "")
}

// TestTrailRequests is a file the printer already held, which makes no
// transfer: whoever told the server to print it is named, until a print of it
// finishes.
func TestTrailRequests(t *testing.T) {
	w := newTrail(t)
	w.ask("c1", "a", "usb/held.bgcode", "m2")
	w.ended("a", "usb/held.bgcode", OutcomeCancelled)
	w.want("a file sent long ago", "a", "usb/held.bgcode", "", "requested U2two")
	w.ended("a", "usb/held.bgcode", OutcomeFinished)
	w.want("a reprint after it finished", "a", "usb/held.bgcode", "", "")

	const shared = "usb/shared.bgcode"

	w.send("t1", "a", shared, "m1")
	w.ask("c2", "a", shared, "m2")
	w.want("one person's file, asked for by another", "a", shared, "", "requested U2two")
	w.ended("a", shared, OutcomeFinished)
	w.want("a reprint of it", "a", shared, "", "uploaded U1one")

	w.ask("c3", "a", shared, "")
	w.want("asked for by a module", "a", shared, "", "uploaded U1one")

	// The end of the print before is reported up to a flush late, after the
	// next request.
	w.ask("c4", "a", shared, "m2")
	w.note(Event{Kind: EventJobSettled, Device: "a", Job: Job{
		File: "shared.bgcode", Folder: "usb", Outcome: OutcomeFinished, Ended: w.clock.Add(-2 * time.Second),
	}})
	w.want("asked for as the print before was reported", "a", shared, "", "requested U2two")

	w.send("t2", "a", shared, "hand1")
	w.want("a file replaced since", "a", shared, "", "uploaded byhand")
}

// TestTrailLeavesOutRefusals is a start the printer or the server refused: it
// did nothing, so who sent it is not named, and an earlier one still is.
func TestTrailLeavesOutRefusals(t *testing.T) {
	w := newTrail(t)
	w.send("t1", "a", bracket, "m1")
	w.ask("c1", "a", bracket, "m2")
	w.records["c1"] = Instruction{Account: "m2", Requested: w.clock, Refused: true}
	w.want("only a refusal", "a", bracket, "", "uploaded U1one")

	w.ask("c2", "b", bracket, "m2")
	w.ask("c3", "b", bracket, "m1")
	w.records["c3"] = Instruction{Account: "m1", Requested: w.clock, Refused: true}
	w.want("a refusal after a request", "b", bracket, "", "requested U2two")
}

// TestTrailUnsureNamesNobody is every case where the last person known is not
// surely the one whose file is on the printer.
func TestTrailUnsureNamesNobody(t *testing.T) {
	ctx := context.Background()

	w := newTrail(t)
	w.send("t1", "a", bracket, "m1")
	w.began(transfer("t2", "a", bracket, ""))
	w.want("replaced by somebody the server has not named yet", "a", bracket, "", "")

	if err := w.ReadRunning(ctx, "t2"); err == nil {
		t.Error("a transfer the server no longer lists was not reported")
	}

	w.server.list = []Transfer{transfer("t2", "a", bracket, "")}
	if err := w.ReadRunning(ctx, "t2"); err == nil {
		t.Error("a transfer with no account was not reported")
	}

	w.want("a transfer with no account", "a", bracket, "", "")

	w = newTrail(t)
	w.send("t1", "a", bracket, "m1")
	w.ask("c1", "a", bracket, "m2")
	w.landed("t9", "a", true)
	w.want("a file landed whose start was missed", "a", bracket, "", "")
	w.send("t2", "b", bracket, "m1")
	w.landed("t8", "a", true)
	w.want("the same on another printer", "b", bracket, "", "uploaded U1one")

	w = newTrail(t)
	w.send("t1", "a", bracket, "m1")
	w.ask("c1", "a", bracket, "m2")
	w.Forget()
	w.want("events were missed", "a", bracket, "", "")

	w.server.err = errors.New("the server answered 500")
	if err := w.ReadRunning(ctx, ""); err == nil {
		t.Error("a server failure was not reported")
	}
}

// TestTrailLateAnswers is a list of the running transfers that is old by the
// time it is read. Who began a transfer stays true; where its file is does not.
func TestTrailLateAnswers(t *testing.T) {
	t1 := transfer("t1", "a", bracket, "m1")

	w := newTrail(t)
	w.began(t1)
	w.server.list = []Transfer{t1}
	w.server.meanwhile = func() { w.landed("t1", "a", false) }
	w.read("t1")
	w.want("cancelled meanwhile", "a", bracket, "", "")

	w = newTrail(t)
	w.began(t1)
	w.server.list = []Transfer{t1}
	w.server.meanwhile = func() { w.landed("t1", "a", true); w.began(transfer("t2", "a", bracket, "")) }
	w.read("t1")
	w.want("replaced meanwhile", "a", bracket, "", "")

	w = newTrail(t)
	w.began(t1)
	w.server.list = []Transfer{t1}
	w.server.meanwhile = w.Forget
	w.read("t1")
	w.want("events missed meanwhile", "a", bracket, "", "")

	// Reading what runs now records the files too, so it is read again.
	w = newTrail(t)
	w.server.list = []Transfer{t1}
	w.server.meanwhile = func() { w.landed("t1", "a", false); w.server.list = nil }
	w.read("")
	w.want("a file listed, then cancelled", "a", bracket, "", "")

	if w.server.reads != 2 {
		t.Errorf("read %d times, want twice", w.server.reads)
	}

	// A list read for one transfer names another whose event is still to
	// come, and which has ended by the time it does.
	w = newTrail(t)
	w.began(t1)
	w.server.list = []Transfer{t1, transfer("t2", "b", bracket, "m2")}
	w.read("t1")

	if w.began(transfer("t2", "b", bracket, "")) {
		t.Error("asks again who began a transfer already named")
	}

	w.want("named before its event came", "b", bracket, "", "uploaded U2two")
}

// TestTrailReadsWhatIsRunning names the sender of a file that was on its way
// before the bot read events, and keeps to what it knows of one it saw begin.
func TestTrailReadsWhatIsRunning(t *testing.T) {
	w := newTrail(t)
	w.server.list = []Transfer{transfer("t1", "a", bracket, "m1"), transfer("t2", "b", "usb/hook.bgcode", "")}
	w.read("")
	w.want("a file already on its way", "a", bracket, "", "uploaded U1one")
	w.want("a file nobody is named for", "b", "usb/hook.bgcode", "", "")

	w.landed("t1", "a", true)
	w.want("once it landed", "a", bracket, "", "uploaded U1one")
}

// TestTrailFolders is one name in two folders of one printer.
func TestTrailFolders(t *testing.T) {
	w := newTrail(t)
	w.send("t1", "a", "usb/jobs/part.bgcode", "m1")
	w.send("t2", "a", "usb/part.bgcode", "m2")
	w.want("in the folder", "a", "/usb/jobs/part.bgcode", "", "uploaded U1one")
	w.want("at the top", "a", "/usb/part.bgcode", "", "uploaded U2two")

	// A printer reports a long folder name by its short one, which may be
	// that of another folder.
	w.send("t3", "a", "usb/Summer prints/part.bgcode", "m1")
	w.want("in a folder nobody is sure of", "a", "/usb/SUMMER~1/part.bgcode", "", "")
	w.ask("c1", "a", "usb/Summer prints/part.bgcode", "m2")
	w.want("started through the server there", "a", "/usb/SUMMER~1/part.bgcode", "c1", "started U2two")
	w.want("an instruction for the other folder", "a", "/usb/part.bgcode", "c1", "uploaded U2two")
}

// TestTrailDoubtsTheInstruction is the server handing an instruction that
// started nothing to a later print, which its sender did not start.
func TestTrailDoubtsTheInstruction(t *testing.T) {
	w := newTrail(t)
	w.ask("c1", "a", "usb/mine.bgcode", "m1")
	w.want("another file's instruction", "a", "usb/theirs.bgcode", "c1", "")
	w.send("t1", "a", "usb/theirs.bgcode", "m2")
	w.want("the same, with the file's sender known", "a", "usb/theirs.bgcode", "c1", "uploaded U2two")
	w.Forget()
	w.want("the same after events were missed", "a", "usb/theirs.bgcode", "c1", "")
	w.want("its own file after events were missed", "a", "usb/mine.bgcode", "c1", "started U1one")

	w.send("t2", "a", "usb/mine.bgcode", "m2")
	w.want("its file was replaced", "a", "usb/mine.bgcode", "c1", "uploaded U2two")

	// Nothing is held against an instruction that cannot be compared.
	w.ask("c2", "a", "usb/LONGNA~1.BGC", "m1")
	w.want("asked for by its short name", "a", "usb/long name.bgcode", "c2", "started U1one")
	w.want("a file nobody is sure of", "a", "", "c2", "started U1one")
	w.records["c3"] = Instruction{Account: "m2", Requested: w.clock}
	w.want("one from before the bot started", "a", bracket, "c3", "started U2two")
	w.records["c4"] = Instruction{Account: "m2"}
	w.want("one whose record has no time", "a", bracket, "c4", "started U2two")

	w.clock = w.clock.Add(startWithin + time.Second)
	w.want("one from long before", "a", bracket, "c3", "")
}

// TestKnownStaysAsItWas is a print posted long after it started: what happened
// in between is about other prints.
func TestKnownStaysAsItWas(t *testing.T) {
	w := newTrail(t)
	w.send("t1", "a", bracket, "m1")
	known := w.Known("a")
	w.send("t2", "a", bracket, "m2")
	w.wantKnown(known, "a file replaced after the print", bracket, "", "uploaded U1one")

	w = newTrail(t)
	known = w.Known("a")
	w.ask("c1", "a", bracket, "m1")
	w.wantKnown(known, "a request made after the print", bracket, "", "")

	// Who sent the file may be learned after the print started.
	w = newTrail(t)
	tr := transfer("t1", "a", bracket, "m1")
	w.began(tr)
	known = w.Known("a")
	w.server.list = []Transfer{tr}
	w.read("t1")
	w.wantKnown(known, "an answer that came after the print", bracket, "", "uploaded U1one")
}

// TestTrailKeepsGoingPastAFailure names the file's sender when the server does
// not say who started the print, or does not say it in time, and reports the
// failure too.
func TestTrailKeepsGoingPastAFailure(t *testing.T) {
	w := newTrail(t)
	w.send("t1", "a", bracket, "m1")

	for _, command := range []string{"broken", "slow"} {
		ctx, cancel := context.WithTimeout(context.Background(), recordsTimeout+3*time.Second)

		who, credit, err := w.Who(ctx, w.Known("a"), Job{File: "bracket.bgcode", Folder: "usb", CommandID: command})
		if err == nil || who == nil || who.Chat != "U1" || credit != CreditUploaded || ctx.Err() != nil {
			t.Errorf("%s: Who = %+v, %q, %v", command, who, credit, err)
		}

		cancel()
	}
}

// TestTrailIsBounded keeps the newest instructions only, and nothing past its
// time.
func TestTrailIsBounded(t *testing.T) {
	w := newTrail(t)
	w.send("t1", "a", bracket, "m1")

	for range keepAsked + 10 {
		w.ask("old", "a", bracket, "m1")
	}

	w.ask("new", "a", bracket, "m1")

	if n := len(w.asked); n != keepAsked || w.asked[n-1].command != "new" {
		t.Errorf("%d instructions kept, the last %q", n, w.asked[n-1].command)
	}

	w.clock = w.clock.Add(trailFor + time.Second)
	w.Known("a")

	if len(w.asked)+len(w.uploads)+len(w.Trail.began) != 0 {
		t.Errorf("kept past their time: %d asked, %d uploads, %d senders", len(w.asked), len(w.uploads), len(w.Trail.began))
	}
}

func TestPlaceOf(t *testing.T) {
	for file, want := range map[string]Place{
		"":                      {},
		"/":                     {},
		"bracket.bgcode":        {Name: "bracket.bgcode"},
		"/usb/bracket.bgcode":   {Folder: "usb", Name: "bracket.bgcode"},
		"usb/a b/c/part.bgcode": {Folder: "usb/a b/c", Name: "part.bgcode"},
		"usb//a/./part.bgcode":  {Folder: "usb/a", Name: "part.bgcode"},
	} {
		if got := PlaceOf(file); got != want {
			t.Errorf("PlaceOf(%q) = %+v, want %+v", file, got, want)
		}
	}
}

func TestAskedForAnother(t *testing.T) {
	const other = "usb/other.bgcode"

	now := Job{Folder: "usb", File: "part.bgcode", Started: start.Add(time.Hour)}

	for name, c := range map[string]struct {
		files []string
		ago   time.Duration
		want  bool
	}{
		"nothing asked":              {nil, 0, false},
		"another file":               {[]string{other}, 17 * time.Second, true},
		"this file":                  {[]string{"usb/part.bgcode"}, 17 * time.Second, false},
		"another file, then this":    {[]string{other, "usb/part.bgcode"}, 17 * time.Second, false},
		"another file, long before":  {[]string{other}, startWithin + time.Second, false},
		"a short name may be either": {[]string{"usb/OTHER~1.BGC"}, 17 * time.Second, false},
	} {
		k := &Known{}
		for _, f := range c.files {
			k.asked = append(k.asked, asked{at: now.Started.Add(-c.ago), place: PlaceOf(f)})
		}

		if got := k.AskedForAnother(now); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}

	if (*Known)(nil).AskedForAnother(now) {
		t.Error("with no trail, another file was asked for")
	}
}
