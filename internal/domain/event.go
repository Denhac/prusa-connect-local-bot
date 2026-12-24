package domain

import (
	"context"
	"time"
)

// EventKind is what happened.
type EventKind string

// The events the bot reacts to. internal/connect turns the server's event
// types into these.
const (
	EventJobStarted    EventKind = "job.started"
	EventJobSettled    EventKind = "job.settled"
	EventIssuesChanged EventKind = "issues.changed"
	EventStateChanged  EventKind = "state.changed"
	EventPresence      EventKind = "presence.changed"
	EventArrived       EventKind = "arrived"
	EventDeparted      EventKind = "departed"
	EventRecordChanged EventKind = "record.changed"
	// A file began its way to a printer, and that way ended.
	EventTransferBegan   EventKind = "transfer.started"
	EventTransferSettled EventKind = "transfer.settled"
	// EventPrintAsked is the server being told to print a file, before the
	// printer has answered.
	EventPrintAsked EventKind = "print.asked"
)

// Event is one thing that happened to one printer. Only the fields of its
// kind are set.
type Event struct {
	Kind   EventKind
	Device string
	At     time.Time

	// Job is the print, for the two job kinds. For EventPrintAsked only its
	// file and CommandID are set.
	Job Job
	// Known is what the trail held as a print started, for EventJobStarted.
	// The status loop's reader sets it.
	Known *Known
	// Transfer is the file on its way, for the two transfer kinds.
	Transfer Transfer
	// Issues and Dialog are the whole list, for EventIssuesChanged.
	Issues []Issue
	Dialog *Dialog
	// Connected is whether the printer is reachable, for EventPresence,
	// EventArrived (true) and EventDeparted (false).
	Connected bool
	// State is the machine's new word, for EventStateChanged.
	State string
	// Name is the printer's name, for EventRecordChanged.
	Name string
}

// Transfer is one file on its way to a printer.
type Transfer struct {
	ID     string
	Device string
	// Place is where the file goes. The end of a transfer does not say it.
	Place Place
	// Landed is whether the whole file arrived, for EventTransferSettled.
	Landed bool
	// By is the account that began it. No event says it, only the server's
	// list of the running transfers.
	By string
}

// Events is the server's event stream. internal/connect implements it.
type Events interface {
	// Run calls handle with each batch until ctx ends. resync is true when
	// continuity is gone, and the caller then reads the fleet again.
	Run(ctx context.Context, handle func(ctx context.Context, batch []Event, resync bool)) error
}
