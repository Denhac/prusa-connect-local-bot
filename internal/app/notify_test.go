package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
	"github.com/denhac/prusa-connect-local-bot/internal/store"
)

// chatLog records every call, as "kind channel/thread: text".
type chatLog struct {
	mu    sync.Mutex
	calls []string
	n     int
}

func (c *chatLog) add(format string, args ...any) string {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.n++
	c.calls = append(c.calls, fmt.Sprintf(format, args...))

	return fmt.Sprintf("ts%d", c.n)
}

func (c *chatLog) Post(_ context.Context, channel string, m domain.Message) (string, error) {
	return c.add("post %s: %s%s", channel, m.Plain(), byline(m)), nil
}

// byline is how the log shows a message's byline.
func byline(m domain.Message) string {
	if m.Byline == nil {
		return ""
	}

	return " [" + m.Byline.Text + " " + m.Byline.Who.Name + "]"
}

func (c *chatLog) Reply(_ context.Context, channel, thread string, m domain.Message) (string, error) {
	return c.add("reply %s/%s: %s", channel, thread, m.Plain()), nil
}

func (c *chatLog) Update(_ context.Context, channel, id string, m domain.Message) error {
	c.add("update %s/%s: %s%s", channel, id, m.Plain(), byline(m))

	return nil
}

func (c *chatLog) Upload(_ context.Context, channel, thread string, _ []byte, _ string) error {
	c.add("upload %s/%s", channel, thread)

	return nil
}

func (c *chatLog) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return strings.Join(c.calls, "\n")
}

type oneCamera struct{}

func (oneCamera) Has(device string) bool { return device == "a" }

func (oneCamera) Still(context.Context, string) ([]byte, error) { return []byte{0xff, 0xd8}, nil }

// printing is a fleet with one printer and, optionally, a print on its bed or
// just ended.
type printing struct {
	current *domain.Job
	ended   []domain.Job
}

func (p printing) Printers(context.Context) ([]domain.Printer, error) {
	return []domain.Printer{{ID: "a", Name: "MK4S-1", Connected: true}}, nil
}

func (p printing) Jobs(context.Context, string) (*domain.Job, *domain.Job, error) {
	return p.current, nil, nil
}

func (p printing) History(context.Context, string, time.Time, int) ([]domain.Job, error) {
	return p.ended, nil
}

var at = time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)

func loopOver(t *testing.T, dir string, fleet domain.Fleet, chat domain.Chat) *notifyLoop {
	t.Helper()

	s, st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	return newNotifyLoop(slog.New(slog.DiscardHandler), s, st.Status, domain.DefaultNotifyConfig(),
		fleet, noEvents{}, chat, oneCamera{}, "C0BOTS", "0.2.0", func() time.Time { return at })
}

// TestAPrintThroughTheLoop posts a start, then threads the end and its still
// under that start, then restarts and posts nothing again.
func TestAPrintThroughTheLoop(t *testing.T) {
	dir := t.TempDir()
	chat := &chatLog{}
	l := loopOver(t, dir, printing{}, chat)
	ctx := context.Background()

	l.announce(ctx)
	l.rebuild(ctx)

	started := domain.Job{ID: "j1", File: "bracket.bgcode", Started: at}
	ended := started
	ended.Outcome, ended.Ended = domain.OutcomeFinished, at.Add(time.Hour)

	l.apply(ctx, []domain.Event{{Kind: domain.EventJobStarted, Device: "a", Job: started, At: at}})
	l.apply(ctx, []domain.Event{{Kind: domain.EventJobSettled, Device: "a", Job: ended, At: at.Add(time.Hour)}})

	want := "post C0BOTS: 🤖 Printer bot 0.2.0 started.\n" +
		"post C0BOTS: ▶ MK4S-1 started bracket.bgcode\n" +
		"reply C0BOTS/ts2: ✅ Finished in 1 h 00 min\n" +
		"upload C0BOTS/ts2\n" +
		"update C0BOTS/ts2: ✅ MK4S-1 finished bracket.bgcode"
	if got := chat.String(); got != want {
		t.Fatalf("posted\n%s\nwant\n%s", got, want)
	}

	// A restart within a minute, with the print already in the history.
	again := &chatLog{}
	l2 := loopOver(t, dir, printing{ended: []domain.Job{ended}}, again)
	l2.announce(ctx)
	l2.rebuild(ctx)
	l2.apply(ctx, []domain.Event{{Kind: domain.EventJobSettled, Device: "a", Job: ended, At: at.Add(time.Hour)}})

	if got := again.String(); got != "" {
		t.Errorf("a restart posted\n%s", got)
	}
}

// TestAReplyWithNoThreadIsPosted is a thread whose message the state file
// lost: the reply goes out as a message of its own.
func TestAReplyWithNoThreadIsPosted(t *testing.T) {
	chat := &chatLog{}
	l := loopOver(t, t.TempDir(), printing{}, chat)

	l.execute(context.Background(), []domain.Action{
		{Kind: domain.ActReply, Thread: "job/missing", Message: domain.Message{Lines: []string{"🔌 back"}}},
		{Kind: domain.ActUpdate, Thread: "job/missing", Message: domain.Message{Lines: []string{"x"}}},
	})

	if got := chat.String(); got != "post C0BOTS: 🔌 back" {
		t.Errorf("posted\n%s", got)
	}
}

func TestReceiveNeverBlocks(t *testing.T) {
	l := loopOver(t, t.TempDir(), printing{}, &chatLog{})

	for range inQueue + 5 {
		l.receive(context.Background(), []domain.Event{{Kind: domain.EventRecordChanged, Device: "a"}}, false)
	}

	if !l.resync.Load() {
		t.Error("a full queue did not ask for a resync")
	}
}

// TestTheLoopSparesTheCard writes the state file at once when what matters
// for posting changes, and when only its times change, at most every
// flushEvery.
func TestTheLoopSparesTheCard(t *testing.T) {
	dir := t.TempDir()
	l := loopOver(t, dir, printing{}, nil)

	clock := at
	l.now = func() time.Time { return clock }

	path := filepath.Join(dir, store.FileName)
	writes := func() time.Time {
		info, err := os.Stat(path)
		if err != nil {
			return time.Time{}
		}

		return info.ModTime()
	}

	l.flush()
	old := at.Add(-time.Hour)
	_ = os.Chtimes(path, old, old) // a mark: a new write moves it

	for range 9 { // nine minutes of heartbeats
		clock = clock.Add(time.Minute)
		l.state.LastAlive = clock
		l.save()
	}

	if !writes().Equal(old) {
		t.Fatal("a heartbeat was written before flushEvery")
	}

	l.state.Threads = map[string]store.Thread{"job/1": {Channel: "C0BOTS", TS: "1.2"}}
	l.save()

	if writes().Equal(old) {
		t.Fatal("a new thread was not written at once")
	}

	_ = os.Chtimes(path, old, old)
	clock = clock.Add(flushEvery)
	l.state.LastAlive = clock
	l.save()

	if writes().Equal(old) {
		t.Error("the heartbeat was not written after flushEvery")
	}
}

// server is the parts of the server that say who did what: c1 was sent by
// account m1, refused too, any other instruction is a failure, and running is the files on
// their way. It is also a fleet of one printer, whose print on the bed and the
// one before it a test sets.
type server struct {
	printing
	mu      sync.Mutex
	running []domain.Transfer
	// beds is what each read of the prints answers, the last one from then on.
	beds  []bed
	reads int
}

type bed struct{ current, last *domain.Job }

func (s *server) Instruction(_ context.Context, command string) (domain.Instruction, error) {
	switch command {
	case "c1":
		return domain.Instruction{Account: "m1", Requested: at}, nil
	case "refused":
		return domain.Instruction{Account: "m1", Requested: at, Refused: true}, nil
	}

	return domain.Instruction{}, errors.New("the server answered 500")
}

func (s *server) List(context.Context) ([]domain.Account, error) {
	return []domain.Account{{ID: "m1", Username: "example"}, {ID: "m2", Username: "other"}}, nil
}

func (s *server) Running(context.Context) ([]domain.Transfer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.running, nil
}

func (s *server) Jobs(context.Context, string) (*domain.Job, *domain.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.beds) == 0 {
		return nil, nil, nil
	}

	b := s.beds[min(s.reads, len(s.beds)-1)]
	s.reads++

	return b.current, b.last, nil
}

func (s *server) set(running ...domain.Transfer) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.running = running
}

func (s *server) bed(beds ...bed) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.beds, s.reads = beds, 0
}

// follows is a loop over the server, that waits little for a file's name.
func (s *server) follows(t *testing.T, dir string, chat domain.Chat) *notifyLoop {
	t.Helper()

	l := loopOver(t, dir, s, chat)
	l.settleFor, l.settleAsked, l.settleEvery = 40*time.Millisecond, 200*time.Millisecond, 10*time.Millisecond
	l.trail = domain.NewTrail(domain.TrailConfig{
		Senders: s, Transfers: s, People: domain.People{Accounts: s},
		Now: func() time.Time { return at }, Log: slog.New(slog.DiscardHandler),
	})

	return l
}

func jobOf(id, file, command string) domain.Job {
	return domain.Job{ID: id, File: file, Folder: "usb", Started: at, CommandID: command}
}

func ended(j domain.Job, outcome string) domain.Job {
	j.Outcome, j.Ended, j.CommandID = outcome, at.Add(time.Hour), ""

	return j
}

func event(kind domain.EventKind, j domain.Job) domain.Event {
	return domain.Event{Kind: kind, Device: "a", Job: j, At: at}
}

// upload is a file an account sends, whole. The loop does nothing meanwhile,
// as when it waits for Slack, and by the time it looks the transfer has ended.
func upload(ctx context.Context, l *notifyLoop, s *server, id, file, account string) {
	tr := domain.Transfer{ID: id, Device: "a", Place: domain.PlaceOf("usb/" + file), By: account}
	s.set(tr)
	l.receive(ctx, []domain.Event{{Kind: domain.EventTransferBegan, Device: "a", Transfer: tr, At: at}}, false)
	l.asking.Wait()
	s.set()
	l.receive(ctx, []domain.Event{{
		Kind: domain.EventTransferSettled, Device: "a", Transfer: domain.Transfer{ID: id, Device: "a", Landed: true}, At: at,
	}}, false)
}

// drain applies every batch that waits.
func drain(ctx context.Context, l *notifyLoop) {
	for len(l.in) > 0 {
		l.apply(ctx, <-l.in)
	}
}

func mustContain(t *testing.T, got string, wants ...string) {
	t.Helper()

	for _, want := range wants {
		if !strings.Contains(got+"\n", want+"\n") {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

// TestTheLoopNamesWhoStartedAPrint asks who sent the instruction a start
// carries, and posts the start without a name when nobody can say.
func TestTheLoopNamesWhoStartedAPrint(t *testing.T) {
	chat := &chatLog{}
	l := (&server{}).follows(t, t.TempDir(), chat)
	ctx := context.Background()

	l.rebuild(ctx)

	first := jobOf("j1", "bracket.bgcode", "c1")

	l.receive(ctx, []domain.Event{event(domain.EventJobStarted, first)}, false)
	l.receive(ctx, []domain.Event{event(domain.EventJobSettled, ended(first, domain.OutcomeFinished))}, false)
	l.receive(ctx, []domain.Event{
		event(domain.EventJobStarted, jobOf("j2", "hook.bgcode", "c2")),
		event(domain.EventJobStarted, jobOf("j3", "clip.bgcode", "")),
	}, false)
	drain(ctx, l)

	want := "post C0BOTS: ▶ MK4S-1 started bracket.bgcode [Started by example]\n" +
		"reply C0BOTS/ts1: ✅ Finished in 1 h 00 min\n" +
		"upload C0BOTS/ts1\n" +
		"update C0BOTS/ts1: ✅ MK4S-1 finished bracket.bgcode [Started by example]\n" +
		"post C0BOTS: ▶ MK4S-1 started hook.bgcode\n" +
		"post C0BOTS: ▶ MK4S-1 started clip.bgcode"
	if got := chat.String(); got != want {
		t.Errorf("posted\n%s\nwant\n%s", got, want)
	}

	// The status command reads the same names.
	if by, ok := l.Byline("j1"); !ok || by.Text != "Started by" || by.Who.Name != "example" {
		t.Errorf("j1 names %+v, %v", by, ok)
	}

	if by, ok := l.Byline("j3"); ok {
		t.Errorf("a print of nobody names %+v", by)
	}
}

// TestTheLoopNamesWhoSentAFile is a print backed out of at the printer and
// started again from its screen: the second start names who sent the file, and
// keeps saying so once it has ended.
func TestTheLoopNamesWhoSentAFile(t *testing.T) {
	dir := t.TempDir()
	chat := &chatLog{}
	srv := &server{}
	l := srv.follows(t, dir, chat)
	ctx := context.Background()

	l.rebuild(ctx)
	upload(ctx, l, srv, "t1", "bracket.bgcode", "m1")

	remote, screen := jobOf("j1", "bracket.bgcode", "c1"), jobOf("j2", "bracket.bgcode", "")
	srv.bed(bed{current: &remote})
	l.receive(ctx, []domain.Event{event(domain.EventPrintAsked, remote), event(domain.EventJobStarted, remote)}, false)
	drain(ctx, l)

	srv.bed(bed{current: &screen, last: &remote})
	l.receive(ctx, []domain.Event{
		event(domain.EventJobSettled, ended(remote, domain.OutcomeCancelled)), event(domain.EventJobStarted, screen),
	}, false)
	drain(ctx, l)

	// The outcome comes after a restart, so the credit is read back from the
	// state file.
	l.flush()

	l2 := loopOver(t, dir, printing{}, chat)
	l2.rebuild(ctx)
	l2.apply(ctx, []domain.Event{event(domain.EventJobSettled, ended(screen, domain.OutcomeFinished))})

	mustContain(t, chat.String(),
		"post C0BOTS: ▶ MK4S-1 started bracket.bgcode [Started by example]",
		"update C0BOTS/ts1: ⏹ MK4S-1 cancelled bracket.bgcode [Started by example]",
		"post C0BOTS: ▶ MK4S-1 started bracket.bgcode [Uploaded by example]",
		"update C0BOTS/ts5: ✅ MK4S-1 finished bracket.bgcode [Uploaded by example]",
	)
}

// TestTheLoopWaitsForTheFile is a print the server first has under the file of
// the one before it. Its post has its own file, and names who that belongs to.
func TestTheLoopWaitsForTheFile(t *testing.T) {
	ctx := context.Background()
	before := ended(jobOf("j1", "old.bgcode", ""), domain.OutcomeFinished)
	early, right := jobOf("j2", "old.bgcode", ""), jobOf("j2", "new.bgcode", "")

	for name, tc := range map[string]struct {
		command string
		beds    []bed
		want    string
	}{
		"started through the server": {
			"c1", []bed{{&early, &before}, {&early, &before}, {&right, &before}},
			"started new.bgcode [Started by example]",
		},
		"started at the screen": {
			"", []bed{{&early, &before}, {&right, &before}},
			"started new.bgcode",
		},
		"a reprint": {
			"", []bed{{&early, &before}},
			"started old.bgcode [Uploaded by other]",
		},
		"ended by the time it is read": {
			"", []bed{{nil, &right}},
			"started new.bgcode",
		},
		"gone by the time it is read": {
			"", []bed{{&before, nil}},
			"started old.bgcode",
		},
	} {
		t.Run(name, func(t *testing.T) {
			chat := &chatLog{}
			srv := &server{}
			l := srv.follows(t, t.TempDir(), chat)
			l.rebuild(ctx)
			upload(ctx, l, srv, "t1", "old.bgcode", "m2")

			srv.bed(tc.beds...)

			if tc.command != "" {
				l.receive(ctx, []domain.Event{event(domain.EventPrintAsked, jobOf("", "new.bgcode", tc.command))}, false)
			}

			l.receive(ctx, []domain.Event{event(domain.EventJobStarted, jobOf("j2", "old.bgcode", tc.command))}, false)
			drain(ctx, l)
			mustContain(t, chat.String(), "post C0BOTS: ▶ MK4S-1 "+tc.want)
		})
	}
}

// TestTheLoopWaitsLongerForAFileJustAskedFor is what an MK4S did on
// 2026-12-28: it was told to print a file, started it 17 seconds later, called
// the instruction refused, and named the file 13 seconds after the start. The
// post named the file of the print before.
func TestTheLoopWaitsLongerForAFileJustAskedFor(t *testing.T) {
	ctx := context.Background()
	before := ended(jobOf("j1", "old.bgcode", ""), domain.OutcomeFinished)
	early, right := jobOf("j2", "old.bgcode", ""), jobOf("j2", "new.bgcode", "")

	late := slices.Repeat([]bed{{&early, &before}}, 8) // longer than settleFor, within settleAsked

	for name, tc := range map[string]struct {
		asked string
		beds  []bed
		want  string
		reads int
	}{
		"its file comes late":             {"new.bgcode", append(late, bed{&right, &before}), "started new.bgcode [Uploaded by example]", 9},
		"the file before, after all":      {"new.bgcode", late, "started old.bgcode", 21},
		"a reprint that was asked for":    {"old.bgcode", late, "started old.bgcode", 5},
		"a print nobody asked for by web": {"", late, "started old.bgcode", 5},
	} {
		t.Run(name, func(t *testing.T) {
			chat := &chatLog{}
			srv := &server{}
			l := srv.follows(t, t.TempDir(), chat)
			l.rebuild(ctx)
			upload(ctx, l, srv, "t1", "new.bgcode", "m1")
			srv.bed(tc.beds...)

			if tc.asked != "" {
				l.receive(ctx, []domain.Event{event(domain.EventPrintAsked, jobOf("", tc.asked, "refused"))}, false)
			}

			l.receive(ctx, []domain.Event{event(domain.EventJobStarted, early)}, false)
			drain(ctx, l)
			mustContain(t, chat.String(), "post C0BOTS: ▶ MK4S-1 "+tc.want)

			if srv.reads != tc.reads {
				t.Errorf("read the prints %d times, want %d", srv.reads, tc.reads)
			}
		})
	}
}

// TestTheLoopNamesWhoItWasThen is a loop that comes to a print late, after the
// file has been replaced: the post names who sent the one that printed.
func TestTheLoopNamesWhoItWasThen(t *testing.T) {
	chat := &chatLog{}
	srv := &server{}
	l := srv.follows(t, t.TempDir(), chat)
	ctx := context.Background()

	l.rebuild(ctx)
	upload(ctx, l, srv, "t1", "x.bgcode", "m1")

	screen := jobOf("j1", "x.bgcode", "")
	srv.bed(bed{current: &screen})
	l.receive(ctx, []domain.Event{event(domain.EventJobStarted, screen)}, false)
	upload(ctx, l, srv, "t2", "x.bgcode", "m2")
	drain(ctx, l)

	mustContain(t, chat.String(), "post C0BOTS: ▶ MK4S-1 started x.bgcode [Uploaded by example]")
}

// TestAGapForgetsWhoSentWhat is events the server says were missed: the trail
// is dropped, and what is on its way now is read again at once.
func TestAGapForgetsWhoSentWhat(t *testing.T) {
	chat := &chatLog{}
	srv := &server{}
	l := srv.follows(t, t.TempDir(), chat)
	ctx := context.Background()

	l.rebuild(ctx)

	// The first batch is a gap too: this file was on its way before it.
	srv.set(domain.Transfer{ID: "t0", Device: "a", Place: domain.PlaceOf("usb/early.bgcode"), By: "m1"})
	l.receive(ctx, []domain.Event{{Kind: domain.EventRecordChanged, Device: "b", At: at}}, false)
	l.asking.Wait()

	early := jobOf("j0", "early.bgcode", "")
	srv.bed(bed{current: &early})
	l.receive(ctx, []domain.Event{event(domain.EventJobStarted, early)}, false)
	drain(ctx, l)
	upload(ctx, l, srv, "t1", "old.bgcode", "m1")

	srv.set(domain.Transfer{ID: "t2", Device: "a", Place: domain.PlaceOf("usb/new.bgcode"), By: "m2"})
	l.receive(ctx, nil, true)
	l.asking.Wait()

	for _, file := range []string{"old.bgcode", "new.bgcode"} {
		j := jobOf("j-"+file, file, "")
		srv.bed(bed{current: &j})
		l.receive(ctx, []domain.Event{event(domain.EventJobStarted, j)}, false)
		drain(ctx, l)
	}

	mustContain(t, chat.String(),
		"post C0BOTS: ▶ MK4S-1 started early.bgcode [Uploaded by example]",
		"post C0BOTS: ▶ MK4S-1 started old.bgcode",
		"post C0BOTS: ▶ MK4S-1 started new.bgcode [Uploaded by other]",
	)
}
