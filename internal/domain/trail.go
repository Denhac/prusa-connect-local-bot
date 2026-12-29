package domain

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Trail remembers who sent each printer its files, and who asked the server to
// print them, so a print started at the printer's own screen can still name a
// person (docs/design.md, "Who sent a file"). It lives in memory only and
// starts empty with the module.
//
// A post mentions the person it names, so whatever leaves a doubt about whose
// file is on the printer drops the name: no name is better than the wrong one.
//
// It is safe for concurrent use, and never holds its lock across a call to the
// server.
type Trail struct {
	cfg TrailConfig

	mu sync.Mutex
	// uploads and asked are oldest first.
	uploads []upload
	asked   []asked
	// began is the account that began each transfer. That never changes, so
	// an answer that comes late is still true.
	began map[string]beganBy
	// changes counts the events that say what is on the printers, so a list
	// of the running transfers read meanwhile is known to be old.
	changes int
}

// TrailConfig is what a trail asks.
type TrailConfig struct {
	Senders   Senders
	Transfers Transfers
	People    People
	Now       func() time.Time
	Log       *slog.Logger
}

// Transfers reads the files on their way to the printers. internal/serverhttp
// implements it.
type Transfers interface {
	// Running is every transfer that has not ended, with the account that
	// began each. The server forgets who began one as soon as it ends.
	Running(ctx context.Context) ([]Transfer, error)
}

const (
	// trailFor is how long an upload, or a request to print, still names
	// someone: long enough for a file sent in the evening and started in the
	// morning.
	trailFor = 24 * time.Hour
	// startWithin is the longest an instruction takes to start its print. A
	// printer was measured to take 94 s. The server hands one that never
	// started anything to the printer's next print, however late.
	startWithin = 10 * time.Minute
	// keepAsked bounds the instructions remembered, which anyone who may
	// operate a printer can add to at will.
	keepAsked = 200
	// recordsTimeout bounds reading the server's records of the instructions,
	// so a slow one leaves time to name who sent the file.
	recordsTimeout = 2 * time.Second
	// maxRequests is how many requests for one file are looked into.
	maxRequests = 3
	// readTries is how often the running transfers are read again when files
	// came or went meanwhile.
	readTries = 3
)

// upload is a file sent to a printer.
type upload struct {
	at       time.Time
	device   string
	place    Place
	transfer string
}

// asked is one instruction to print a file.
type asked struct {
	at      time.Time
	device  string
	place   Place
	command string
	// replaced is that another file has taken its place since.
	replaced bool
	// done is that it no longer says who a print from the screen belongs to:
	// a print of the file has finished since, or events were missed.
	done bool
}

type beganBy struct {
	at      time.Time
	account string
}

// NewTrail builds an empty trail.
func NewTrail(cfg TrailConfig) *Trail {
	cfg.Log = cfg.Log.With("component", "trail")

	return &Trail{cfg: cfg, began: map[string]beganBy{}}
}

// Note takes one event, and reports whether a transfer began whose sender is
// not known, which the caller follows with ReadRunning at once. It does not
// wait on anything.
func (t *Trail) Note(ev Event) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	at := ev.At
	if at.IsZero() {
		at = t.cfg.Now()
	}

	switch ev.Kind {
	case EventTransferBegan:
		t.changes++
		t.dropOld()
		t.add(at, ev.Transfer)

		_, known := t.began[ev.Transfer.ID]

		return !known
	case EventTransferSettled:
		t.changes++
		t.settled(ev.Device, ev.Transfer)
	case EventPrintAsked:
		t.dropOld()

		t.asked = append(t.asked, asked{at: at, device: ev.Device, place: ev.Job.Place(), command: ev.Job.CommandID})
		if len(t.asked) > keepAsked {
			t.asked = t.asked[1:]
		}
	case EventJobSettled:
		// A request is answered by a print that finished. One cancelled at the
		// printer's filament question is the case this is for. A request made
		// after the print ended is for the next one.
		if ev.Job.Outcome != OutcomeFinished {
			return false
		}

		for i, a := range t.asked {
			if a.device == ev.Device && !a.place.differs(ev.Job.Place()) && !a.at.After(ev.Job.Ended) {
				t.asked[i].done = true
			}
		}
	}

	return false
}

// add records a file on its way. Whatever may have been in its place is no
// longer there, and neither is what was said about it. t.mu is held.
func (t *Trail) add(at time.Time, tr Transfer) {
	if slices.ContainsFunc(t.uploads, func(u upload) bool { return u.transfer == tr.ID }) {
		return
	}

	t.uploads = slices.DeleteFunc(t.uploads, func(u upload) bool {
		return u.device == tr.Device && !u.place.differs(tr.Place)
	})
	t.uploads = append(t.uploads, upload{at: at, device: tr.Device, place: tr.Place, transfer: tr.ID})

	for i, a := range t.asked {
		if a.device == tr.Device && !a.place.differs(tr.Place) {
			t.asked[i].replaced = true
		}
	}
}

// settled takes the end of a transfer. t.mu is held.
func (t *Trail) settled(device string, tr Transfer) {
	known := slices.ContainsFunc(t.uploads, func(u upload) bool { return u.transfer == tr.ID })

	switch {
	case known && !tr.Landed:
		t.uploads = slices.DeleteFunc(t.uploads, func(u upload) bool { return u.transfer == tr.ID })
	case !known && tr.Landed:
		// Its start was missed, and its end does not say which file it was,
		// so it may be any on this printer.
		t.uploads = slices.DeleteFunc(t.uploads, func(u upload) bool { return u.device == device })

		for i, a := range t.asked {
			if a.device == device {
				t.asked[i].replaced = true
			}
		}
	}
}

// dropOld forgets what is past trailFor. t.mu is held.
func (t *Trail) dropOld() {
	old := func(at time.Time) bool { return t.cfg.Now().Sub(at) > trailFor }

	t.uploads = slices.DeleteFunc(t.uploads, func(u upload) bool { return old(u.at) })
	t.asked = slices.DeleteFunc(t.asked, func(a asked) bool { return old(a.at) })

	for id, b := range t.began {
		if old(b.at) {
			delete(t.began, id)
		}
	}
}

// Forget is for when events were missed: any file may have been replaced
// meanwhile. Which file an instruction was for stays true.
func (t *Trail) Forget() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.changes++
	t.uploads = nil

	for i := range t.asked {
		t.asked[i].done = true
	}
}

// ReadRunning asks the server who began the transfers running now. want is the
// transfer the caller asks for, and it is an error when the server no longer
// names who began it. With "", the files on their way are recorded too, for
// when their start was missed.
func (t *Trail) ReadRunning(ctx context.Context, want string) error {
	for range readTries {
		t.mu.Lock()
		changes := t.changes
		t.mu.Unlock()

		running, err := t.cfg.Transfers.Running(ctx)
		if err != nil {
			return fmt.Errorf("the running transfers: %w", err)
		}

		if t.learn(running, want == "", changes) {
			break
		}
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	if _, known := t.began[want]; want != "" && !known {
		return fmt.Errorf("the server did not say who began transfer %s", want)
	}

	return nil
}

// learn takes the running transfers, and with record, the files themselves. It
// reports false when files came or went since the list was asked for, so that
// it may name one that is no longer there.
func (t *Trail) learn(running []Transfer, record bool, changes int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.cfg.Now()

	for _, r := range running {
		if r.By != "" {
			t.began[r.ID] = beganBy{at: now, account: r.By}
		}
	}

	if !record {
		return true
	}

	if t.changes != changes {
		return false
	}

	for _, r := range running {
		t.add(now, r)
	}

	return true
}

// Known is what a trail held about one printer as a print started, so that what
// happens before the print is posted changes nothing about it.
type Known struct {
	uploads []upload
	asked   []asked
}

// Known reads what the trail holds about a printer now.
func (t *Trail) Known(device string) *Known {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.dropOld()

	k := &Known{}

	for _, u := range t.uploads {
		if u.device == device {
			k.uploads = append(k.uploads, u)
		}
	}

	for _, a := range t.asked {
		if a.device == device {
			k.asked = append(k.asked, a)
		}
	}

	return k
}

// doubt is why the instruction the server names did not start this print, or
// "" when it may have. One the bot did not see is not doubted here.
func (k *Known) doubt(job Job) string {
	for _, a := range k.asked {
		if a.command != job.CommandID {
			continue
		}

		switch {
		case a.place.differs(job.Place()):
			return "it was for another file"
		case a.replaced:
			return "its file was replaced since"
		}
	}

	return ""
}

// AskedForAnother reports whether the last thing the printer was told to print,
// shortly before the job started, is surely another file than the job's.
func (k *Known) AskedForAnother(job Job) bool {
	if k == nil || len(k.asked) == 0 {
		return false
	}

	last := k.asked[len(k.asked)-1]

	return job.Started.Sub(last.at) <= startWithin && last.place.differs(job.Place())
}

// requests is the instructions to print the file that no print has answered,
// newest first.
func (k *Known) requests(place Place) []string {
	var out []string

	for _, a := range slices.Backward(k.asked) {
		if a.place.same(place) && !a.replaced && !a.done && len(out) < maxRequests {
			out = append(out, a.command)
		}
	}

	return out
}

// Who is the person to name for a print that starts, and what they did: they
// started it through the server, or else asked the server to print this file,
// or else sent the file. nil when nobody is known. An error can come with a
// person, when a better answer could not be read.
//
// known is what the trail held as the print started. A job with no file name
// is one whose file is not sure.
func (t *Trail) Who(ctx context.Context, known *Known, job Job) (*Person, Credit, error) {
	if known == nil {
		known = &Known{}
	}

	records, cancel := context.WithTimeout(ctx, recordsTimeout)
	defer cancel()

	who, failed := t.starter(ctx, records, known, job)
	if who != nil {
		return who, CreditStarted, failed
	}

	uploader := t.uploader(known, job.Place())

	who, err := t.requester(ctx, records, known, job, uploader)
	failed = errors.Join(failed, err)

	if who != nil {
		return who, CreditRequested, failed
	}

	who, err = t.cfg.People.Person(ctx, uploader)
	failed = errors.Join(failed, err)

	if who != nil {
		return who, CreditUploaded, failed
	}

	return nil, CreditStarted, failed
}

// starter is who sent the instruction the server names for the print, when it
// is one that can have started it.
func (t *Trail) starter(ctx, records context.Context, known *Known, job Job) (*Person, error) {
	if job.CommandID == "" {
		return nil, nil
	}

	why := known.doubt(job)
	if why == "" {
		sent, err := t.cfg.Senders.Instruction(records, job.CommandID)
		if err != nil {
			return nil, fmt.Errorf("who sent %s: %w", job.CommandID, err)
		}

		if sent.Requested.IsZero() || job.Started.Sub(sent.Requested) <= startWithin {
			return t.cfg.People.Person(ctx, sent.Account)
		}

		why = "it is from long before"
	}

	t.cfg.Log.Warn("the instruction the server names did not start this print, so its sender is not named for that",
		"command", job.CommandID, "file", job.File, "why", why)

	return nil, nil
}

// requester is who last asked the server to print the file, leaving out what
// was refused. nil when it is the uploader, who is named for sending the file:
// that says more.
func (t *Trail) requester(ctx, records context.Context, known *Known, job Job, uploader string) (*Person, error) {
	for _, command := range known.requests(job.Place()) {
		sent, err := t.cfg.Senders.Instruction(records, command)
		if err != nil {
			return nil, fmt.Errorf("who sent %s: %w", command, err)
		}

		if sent.Refused || sent.Account == "" {
			continue
		}

		if sent.Account == uploader {
			return nil, nil
		}

		return t.cfg.People.Person(ctx, sent.Account)
	}

	return nil, nil
}

// uploader is the account that sent the file, or "".
func (t *Trail) uploader(known *Known, place Place) string {
	t.mu.Lock()
	defer t.mu.Unlock()

	for _, u := range known.uploads {
		if u.place.same(place) {
			return t.began[u.transfer].account
		}
	}

	return ""
}

// Place is where a file lies on a printer: its folder, such as usb/parts, and
// its name. An empty part is one nobody has said.
type Place struct{ Folder, Name string }

// PlaceOf reads a path on a printer, which may start with a slash.
func PlaceOf(file string) Place {
	file = strings.Trim(path.Clean("/"+file), "/")
	if file == "" {
		return Place{}
	}

	folder, name := path.Split(file)

	return Place{Folder: strings.Trim(folder, "/"), Name: name}
}

// same reports whether two places are surely one. A printer's FAT storage does
// not tell upper from lower case.
func (p Place) same(q Place) bool {
	return p.Folder != "" && p.Name != "" && strings.EqualFold(p.Folder, q.Folder) && strings.EqualFold(p.Name, q.Name)
}

// differs reports whether two places are surely not one. Where neither same
// nor differs holds, nobody can tell: a part is missing, or is a short name.
func (p Place) differs(q Place) bool {
	if differ(p.Name, q.Name) {
		return true
	}

	if p.Folder == "" || q.Folder == "" {
		return false
	}

	a, b := strings.Split(p.Folder, "/"), strings.Split(q.Folder, "/")
	if len(a) != len(b) {
		return true
	}

	for i := range a {
		if differ(a[i], b[i]) {
			return true
		}
	}

	return false
}

// shortName is a FAT 8.3 name that stands for a longer one, such as PART~1.BGC.
var shortName = regexp.MustCompile(`^[^.~]{1,6}~[0-9A-Fa-f]{1,6}(\.[^.]{1,3})?$`)

// differ reports whether two names are surely two. A short name may stand for
// any long one, and an empty one says nothing.
func differ(a, b string) bool {
	if a == "" || b == "" || shortName.MatchString(a) != shortName.MatchString(b) {
		return false
	}

	return !strings.EqualFold(a, b)
}
