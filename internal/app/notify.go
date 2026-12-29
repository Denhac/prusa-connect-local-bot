package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
	"github.com/denhac/prusa-connect-local-bot/internal/store"
)

// The pace of the status-message loop.
const (
	tickEvery  = 5 * time.Second
	aliveEvery = time.Minute
	// flushEvery is how often the state file is written when only its times
	// changed. What matters for posting (threads, open issues, the version)
	// is written at once; LastAlive and LastApplied wait, to spare the SD card
	// a write every minute and every event.
	flushEvery   = 10 * time.Minute
	historyLimit = 50
	// inQueue bounds the batches waiting for the loop. When it is full, a
	// batch is dropped and the fleet read again, rather than the event reader
	// blocking the server's stream.
	inQueue      = 64
	stillTimeout = 20 * time.Second
	sendAttempts = 3
	// whoTimeout bounds finding out who started a print, or sent a file, so a
	// slow server or a busy account service never holds back a start post.
	whoTimeout = 5 * time.Second
	// settleFor is how long a print that starts under the name of the one
	// before it is watched for another name, and settleEvery how often it is
	// looked at. settleAsked is how long when the printer was just told to
	// print another file. See settleFile.
	settleFor   = 8 * time.Second
	settleAsked = time.Minute
	settleEvery = time.Second
)

// notifyLoop owns the reducer and the state file, and posts what the reducer
// decides. One goroutine runs it (docs/design.md, "Status to #bots").
type notifyLoop struct {
	log     *slog.Logger
	store   *store.Store
	state   store.Status
	reducer *domain.Notifier
	fleet   domain.Fleet
	events  domain.Events
	chat    domain.Chat
	stills  domain.Stills
	channel string
	version string
	now     func() time.Time
	// trail names who started a print or sent its file; nil leaves prints
	// unnamed. asking is its questions to the server still open.
	trail  *domain.Trail
	asking sync.WaitGroup
	// following is that the trail has seen a first batch. Only the event
	// reader uses it.
	following bool
	// These are the constants of the same names, shorter in a test.
	settleFor, settleAsked, settleEvery time.Duration

	in     chan []domain.Event
	resync atomic.Bool

	mu     sync.Mutex
	status domain.NotifyStatus
	// bylines are who the prints name, for the status command. The map is
	// replaced, never written.
	bylines map[string]domain.Byline

	// saved is the last state written, without its times, and savedAt when.
	saved   []byte
	savedAt time.Time
}

func newNotifyLoop(
	log *slog.Logger, s *store.Store, st store.Status, cfg domain.NotifyConfig,
	fleet domain.Fleet, events domain.Events, chat domain.Chat, stills domain.Stills,
	channel, version string, now func() time.Time,
) *notifyLoop {
	return &notifyLoop{
		log: log.With("component", "notify"), store: s, state: st,
		reducer: domain.NewNotifier(cfg, st.Notify),
		fleet:   fleet, events: events, chat: chat, stills: stills,
		channel: channel, version: version, now: now,
		in:        make(chan []domain.Event, inQueue),
		settleFor: settleFor, settleAsked: settleAsked, settleEvery: settleEvery,
	}
}

// Status is how the loop is doing, for health.
func (l *notifyLoop) Status() domain.NotifyStatus {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.status
}

// Byline is who a print names, for the status command.
func (l *notifyLoop) Byline(job string) (domain.Byline, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	by, ok := l.bylines[job]

	return by, ok
}

// remember takes what the reducer knows into the state to save, and shares who
// the prints name.
func (l *notifyLoop) remember() {
	l.state.Notify = l.reducer.State()
	bylines := l.reducer.Bylines()

	l.mu.Lock()
	defer l.mu.Unlock()

	l.bylines = bylines
}

func (l *notifyLoop) setStatus(change func(*domain.NotifyStatus)) {
	l.mu.Lock()
	defer l.mu.Unlock()

	change(&l.status)
}

// run follows the event stream until ctx ends.
func (l *notifyLoop) run(ctx context.Context) {
	l.setStatus(func(s *domain.NotifyStatus) { s.Running, s.Detail = true, "" })
	defer l.setStatus(func(s *domain.NotifyStatus) { s.Running = false })

	l.announce(ctx)
	l.rebuild(ctx)

	reading := make(chan struct{})

	go func() {
		defer close(reading)

		_ = l.events.Run(ctx, l.receive) // Run logs its own trouble and ends with ctx.
	}()

	tick := time.NewTicker(tickEvery)
	alive := time.NewTicker(aliveEvery)

	defer tick.Stop()
	defer alive.Stop()

	for {
		select {
		case <-ctx.Done():
			<-reading
			l.flush()
			l.asking.Wait()

			return
		case batch := <-l.in:
			if l.resync.Swap(false) {
				l.rebuild(ctx)
			}

			l.apply(ctx, batch)
		case <-tick.C:
			if l.resync.Swap(false) {
				l.rebuild(ctx)
			}

			if actions := l.reducer.Tick(l.now()); len(actions) > 0 {
				l.execute(ctx, actions)
				l.save()
			}
		case <-alive.C:
			l.state.LastAlive = l.now()
			l.save()
		}
	}
}

// receive is called by the event reader. It never blocks the reader.
func (l *notifyLoop) receive(ctx context.Context, batch []domain.Event, resync bool) {
	l.follow(ctx, batch, resync)

	if resync {
		l.log.Info("the server says continuity is gone; reading the fleet again")
		l.resync.Store(true)
	}

	if len(batch) == 0 {
		return
	}

	select {
	case l.in <- batch:
	default:
		l.log.Warn("the status loop is behind; dropping a batch and reading the fleet again", "events", len(batch))
		l.resync.Store(true)
	}
}

// follow keeps the trail of who sent which file. It works here and not in the
// loop, because the server names who began a transfer only while it runs, and
// the loop may be waiting for Slack.
func (l *notifyLoop) follow(ctx context.Context, batch []domain.Event, resync bool) {
	if l.trail == nil {
		return
	}

	// The first batch is taken as a gap too: nobody can tell what happened
	// between the module's start and the subscription.
	if resync || !l.following {
		l.following = true
		l.trail.Forget()
		l.askWhoSent(ctx, "")
	}

	for i, ev := range batch {
		if l.trail.Note(ev) {
			l.askWhoSent(ctx, ev.Transfer.ID)
		}

		if ev.Kind == domain.EventJobStarted {
			batch[i].Known = l.trail.Known(ev.Device)
		}
	}
}

// askWhoSent asks the server, on a goroutine of its own, who began a transfer,
// or what is running when transfer is "".
func (l *notifyLoop) askWhoSent(ctx context.Context, transfer string) {
	l.asking.Go(func() {
		ctx, cancel := context.WithTimeout(ctx, whoTimeout)
		defer cancel()

		if err := l.trail.ReadRunning(ctx, transfer); err != nil && ctx.Err() != context.Canceled {
			l.log.Warn("could not tell who sent a file", "transfer", transfer, "error", err)
		}
	})
}

func (l *notifyLoop) apply(ctx context.Context, batch []domain.Event) {
	now := l.now()

	for _, ev := range batch {
		if ev.Kind == domain.EventJobStarted {
			var sure bool

			ev.Job, sure = l.settleFile(ctx, ev.Device, ev.Job, ev.Known)
			ev.Job.By, ev.Job.Credit = l.who(ctx, ev.Known, ev.Job, sure)
		}

		l.execute(ctx, l.reducer.Apply(ev, now))

		if ev.At.After(l.state.LastApplied) {
			l.state.LastApplied = ev.At
		}
	}

	l.setStatus(func(s *domain.NotifyStatus) { s.LastEvent = now })
	l.save()
}

// settleFile reads what file a print that starts is of, and whether that is
// sure. A printer names a new print before it names its file, and until it
// does the server has the new print under the file of the one before
// (docs/design.md, "Which file a print is of"). So a print under the same file
// as the one before is watched for a while, and is a reprint if that stays.
//
// A printer answers one instruction at a time, and the server asks it for the
// file's name in the same queue. So a print that follows an instruction to
// print another file is watched for longer: its name waits for that answer.
func (l *notifyLoop) settleFile(ctx context.Context, device string, job domain.Job, known *domain.Known) (domain.Job, bool) {
	read := func() (current, last *domain.Job, err error) {
		ctx, cancel := context.WithTimeout(ctx, whoTimeout)
		defer cancel()

		return l.fleet.Jobs(ctx, device)
	}

	for waited := time.Duration(0); ; waited += l.settleEvery {
		current, last, err := read()
		if err != nil {
			l.log.Warn("could not read which file a print is of", "device", device, "error", err)

			return job, false
		}

		var before *domain.Job

		switch {
		case current != nil && current.ID == job.ID:
			job.File, job.Folder, before = current.File, current.Folder, last
		case last != nil && last.ID == job.ID:
			job.File, job.Folder = last.File, last.Folder // it has ended since, with the name it ended under
		default:
			return job, false
		}

		if job.File != "" && (before == nil || job.Place() != before.Place()) {
			return job, true
		}

		limit := l.settleFor
		if known.AskedForAnother(job) {
			limit = l.settleAsked
		}

		if waited >= limit {
			return job, job.File != ""
		}

		select {
		case <-ctx.Done():
			return job, false
		case <-time.After(l.settleEvery):
		}
	}
}

// who is the person to name for a print that starts and what they did, or nil
// when nobody can tell within whoTimeout. The post goes out either way. sure is
// whether the job's file is the one that prints.
func (l *notifyLoop) who(ctx context.Context, known *domain.Known, job domain.Job, sure bool) (*domain.Person, domain.Credit) {
	if l.trail == nil {
		return nil, domain.CreditStarted
	}

	if !sure {
		job.File, job.Folder = "", ""
	}

	ctx, cancel := context.WithTimeout(ctx, whoTimeout)
	defer cancel()

	who, credit, err := l.trail.Who(ctx, known, job)
	if err != nil {
		l.log.Warn("could not tell who started a print", "command", job.CommandID, "error", err)
	}

	return who, credit
}

// announce posts that the module started, when that is news.
func (l *notifyLoop) announce(ctx context.Context) {
	now := l.now()

	if m, post := domain.StartMessage(l.version, l.state.Version, l.state.LastAlive, now); post {
		if _, err := l.chat.Post(ctx, l.channel, m); err != nil {
			l.log.Warn("could not post the start message", "error", err)
		}
	}

	l.state.Version, l.state.LastAlive = l.version, now
	l.flush()
}

// rebuild reads the fleet and hands it to the reducer, which posts what
// changed while the bot was not reading (docs/design.md, "Rebuild").
func (l *notifyLoop) rebuild(ctx context.Context) {
	now := l.now()

	since := l.state.LastApplied
	if since.IsZero() {
		since = now // the first start reports no history
	}

	printers, err := l.fleet.Printers(ctx)
	if err != nil {
		l.log.Warn("could not read the fleet; trying again shortly", "error", err)
		l.setStatus(func(s *domain.NotifyStatus) { s.Detail = "cannot read the fleet" })
		l.resync.Store(true)

		return
	}

	snap := domain.Snapshot{Printers: printers, Current: map[string]*domain.Job{}, Ended: map[string][]domain.Job{}}

	for _, p := range printers {
		if current, _, err := l.fleet.Jobs(ctx, p.ID); err == nil && current != nil {
			snap.Current[p.ID] = current
		}

		if ended, err := l.fleet.History(ctx, p.ID, since, historyLimit); err == nil {
			snap.Ended[p.ID] = ended
		}
	}

	l.execute(ctx, l.reducer.Rebuild(snap, now))
	l.state.LastApplied = now
	l.setStatus(func(s *domain.NotifyStatus) { s.Detail = "" })
	l.save()
}

// execute posts the reducer's actions, keeping each message's id under its
// thread key, so a later reply finds its thread.
func (l *notifyLoop) execute(ctx context.Context, actions []domain.Action) {
	for _, a := range actions {
		thread, ok := l.state.Threads[a.Thread]

		switch {
		case a.Kind == domain.ActUpdate:
			if ok {
				l.attempt(ctx, "update", func() error { return l.chat.Update(ctx, thread.Channel, thread.TS, a.Message) })
			}

			continue
		case a.Kind == domain.ActReply && ok:
			l.attempt(ctx, "reply", func() error {
				_, err := l.chat.Reply(ctx, thread.Channel, thread.TS, a.Message)

				return err
			})
		default:
			// A post, or a reply whose thread was never posted: a message
			// of its own.
			var ts string

			sent := l.attempt(ctx, "post", func() error {
				var err error
				ts, err = l.chat.Post(ctx, l.channel, a.Message)

				return err
			})
			if !sent {
				continue
			}

			thread = store.Thread{Channel: l.channel, TS: ts}
			if a.Kind == domain.ActPost {
				l.state.Threads[a.Thread] = thread
			}
		}

		if a.StillOf != "" {
			l.still(ctx, a.StillOf, thread, a.Message.Plain())
		}
	}

	keys := make([]string, 0, len(l.state.Threads))
	for k := range l.state.Threads {
		keys = append(keys, k)
	}

	for _, k := range l.reducer.Forgotten(keys) {
		delete(l.state.Threads, k)
	}
}

// attempt tries a call a few times, so a short Slack outage loses nothing.
func (l *notifyLoop) attempt(ctx context.Context, what string, call func() error) bool {
	wait := 2 * time.Second

	for i := range sendAttempts {
		err := call()
		if err == nil {
			return true
		}

		if i == sendAttempts-1 || ctx.Err() != nil {
			l.log.Warn("could not post a status message", "action", what, "error", err)
			l.setStatus(func(s *domain.NotifyStatus) { s.Detail = "the last post failed" })

			return false
		}

		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}

		wait *= 2
	}

	return false
}

// still uploads the printer's camera picture into a thread, when it has a
// camera and the camera answers.
func (l *notifyLoop) still(ctx context.Context, device string, thread store.Thread, title string) {
	if l.stills == nil || !l.stills.Has(device) {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, stillTimeout)
	defer cancel()

	jpeg, err := l.stills.Still(ctx, device)
	if err != nil {
		l.log.Info("no still for a status message", "device", device, "error", err)

		return
	}

	if err := l.chat.Upload(ctx, thread.Channel, thread.TS, jpeg, title); err != nil {
		l.log.Warn("could not upload a still", "device", device, "error", err)
	}
}

// save writes the state file when something that matters for posting
// changed, or when only the times changed and flushEvery has passed.
func (l *notifyLoop) save() {
	l.remember()

	facts := l.facts()
	if bytes.Equal(facts, l.saved) && l.now().Sub(l.savedAt) < flushEvery {
		return
	}

	l.write(facts)
}

// flush writes the state file now, as the loop starts and stops.
func (l *notifyLoop) flush() {
	l.remember()
	l.write(l.facts())
}

func (l *notifyLoop) write(facts []byte) {
	if err := l.store.SaveStatus(l.state); err != nil {
		l.log.Error("could not save the state file", "error", err)

		return
	}

	l.saved, l.savedAt = facts, l.now()
}

// facts is the state without its times.
func (l *notifyLoop) facts() []byte {
	st := l.state
	st.LastAlive, st.LastApplied = time.Time{}, time.Time{}

	data, err := json.Marshal(st)
	if err != nil {
		return nil // never equal to what was saved, so it is written
	}

	return data
}
