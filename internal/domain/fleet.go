package domain

import (
	"context"
	"errors"
	"time"
)

// Printer is one printer as the bot needs it.
type Printer struct {
	ID        string
	Name      string
	Model     string
	Connected bool
	// State is the machine's own word for what it is doing, such as IDLE,
	// PRINTING or ATTENTION.
	State string
	// Issues is what the server found wrong with the printer, worst first.
	Issues []Issue
	// Dialog is the question on the printer's screen, while it waits for a person.
	Dialog *Dialog
	Nozzle Temp
	Bed    Temp
}

// Label is how a person knows the printer: its name, or its id when it has none.
func (p Printer) Label() string {
	if p.Name != "" {
		return p.Name
	}

	return p.ID
}

// Temp is one heater's reading.
type Temp struct {
	Now    float64
	Target float64
	Known  bool
}

// Issue is one thing the server found wrong with a printer.
type Issue struct {
	// Reason is the server's token, such as awaiting_operator.
	Reason   string
	Severity string
	// Detail is the machine's own words.
	Detail string
}

// Dialog is what a printer's screen asks while it waits for a person.
// Most come from Prusa's printers as a Code and no words; see Question.
type Dialog struct {
	Title   string
	Text    string
	Code    string
	Buttons []string
}

// Job is one print.
type Job struct {
	ID string
	// File is the name the printer shows for the file, and Folder the one it
	// lies in on the printer, empty when nobody said.
	File   string
	Folder string
	// Progress is the last percentage reported.
	Progress      float64
	TimeRemaining time.Duration
	Started       time.Time
	// Ended is zero while the print runs.
	Ended time.Time
	// Outcome is finished, failed, cancelled or unknown, and empty while the
	// print runs.
	Outcome string
	// Printed is how long the printer says it printed, when it says.
	Printed      time.Duration
	PrintedKnown bool
	// FilamentMM is how much filament the printer says it used, when it says.
	FilamentMM    float64
	FilamentKnown bool
	// CommandID is the server's instruction that started the print, empty for
	// a print started at the printer's own screen. Only the start event
	// carries it.
	CommandID string
	// By is the person to name for the print, when the bot found one, and
	// Credit what they did.
	By     *Person
	Credit Credit
}

// Place is where the print's file lies.
func (j Job) Place() Place { return Place{Folder: j.Folder, Name: j.File} }

// Credit is what the person a print names did.
type Credit string

// The credits.
const (
	// CreditStarted is who started the print through the server. It is empty,
	// so a print in a state file from before 0.17.0 reads as one.
	CreditStarted Credit = ""
	// CreditRequested is who last told the server to print the file, for a
	// print then started at the printer's screen.
	CreditRequested Credit = "requested"
	// CreditUploaded is who sent the file to the printer, for a print started
	// at the printer's screen by a person nobody can name.
	CreditUploaded Credit = "uploaded"
)

// The outcomes the server gives an ended print.
const (
	OutcomeFinished  = "finished"
	OutcomeFailed    = "failed"
	OutcomeCancelled = "cancelled"
	OutcomeUnknown   = "unknown"
)

// Fleet reads the printers the module may see. internal/connect implements
// it over the server's wire.
type Fleet interface {
	Printers(ctx context.Context) ([]Printer, error)
	// Jobs is the print on the bed and the one before it, either of which may
	// be nil.
	Jobs(ctx context.Context, device string) (current, last *Job, err error)
	// History is the prints of one printer that ended since a moment, newest
	// first, at most limit of them.
	History(ctx context.Context, device string, since time.Time, limit int) ([]Job, error)
}

// Senders reads the server's record of an instruction it sent a printer.
// internal/serverhttp implements it.
type Senders interface {
	// Instruction is the zero value when the server has no such record.
	Instruction(ctx context.Context, commandID string) (Instruction, error)
}

// Instruction is the server's record of one instruction to a printer.
type Instruction struct {
	// Account is the id of the account that authorized it, or "" when no
	// account did, such as a module or an app token.
	Account string
	// Requested is when, or zero when the record does not say.
	Requested time.Time
	// Refused is that the server or the printer said no, so it did nothing.
	Refused bool
}

// Stills fetches pictures from the printers' cameras on the server.
// internal/serverhttp implements it.
type Stills interface {
	// Has reports whether the server has a camera for the printer.
	Has(device string) bool
	// Still is the newest JPEG from the printer's camera.
	Still(ctx context.Context, device string) ([]byte, error)
}

// The refusals a Stills answers with.
var (
	ErrNoCamera = errors.New("no camera is set up for this printer")
	// ErrCameraBusy is a camera with no recent picture, which is what live
	// view does: the camera stops taking stills while someone watches.
	ErrCameraBusy = errors.New("the camera has no recent picture: someone may be watching live view")
	// ErrNoPicture is a camera that has not sent a picture yet.
	ErrNoPicture = errors.New("the camera has not sent a picture yet")
)

// Chat posts into channels. internal/slack implements it.
type Chat interface {
	// Post starts a message in a channel and answers its id.
	Post(ctx context.Context, channel string, m Message) (string, error)
	// Reply answers in a message's thread.
	Reply(ctx context.Context, channel, thread string, m Message) (string, error)
	// Update replaces a message.
	Update(ctx context.Context, channel, id string, m Message) error
	// Upload shares a JPEG in a channel, in a thread when thread is set.
	Upload(ctx context.Context, channel, thread string, jpeg []byte, title string) error
}

// ErrNotInChannel is a channel the bot cannot post in until someone invites it.
var ErrNotInChannel = errors.New("the bot is not in the channel")
