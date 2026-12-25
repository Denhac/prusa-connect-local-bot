// Package domain is what the bot does, written without Slack, the server's
// SDK, HTTP or files. It decides which commands exist, who may run them, and
// what each answers. Adapters in the other internal packages connect it to the
// outside, through the interfaces (ports) declared here.
//
// internal/arch holds this package to the standard library.
package domain

// Message is an answer or a post, in a form any chat platform can draw.
// internal/slack is the one place that turns it into Slack's Block Kit.
//
// Every string here is plain text. The renderer escapes it, so text that came
// from a printer or a person cannot become markup.
type Message struct {
	// Title is the heading, if any.
	Title string
	// Lines are paragraphs, in order.
	Lines []string
	// Fields are label and value pairs, drawn as a grid.
	Fields []Field
	// Cards are things with a state, such as printers, one under the other.
	Cards []Card
	// Footer is small text at the end, if any.
	Footer string
	// Link is an address drawn as a link after the lines, if any.
	Link string
	// Buttons are clicks the person can make on the message.
	Buttons []Button
	// Groups are headed lists, each item drawn as code and a line of text.
	// Help uses them.
	Groups []Group
	// Byline names a person after the lines, such as who started a print.
	Byline *Byline
}

// Byline is a few words and a person, such as "Started by" and who.
type Byline struct {
	Text string
	Who  Person
}

// Person is someone a message names: Chat is their chat user, drawn as a
// mention, and Name what to show when there is none.
type Person struct {
	Chat string `json:"chat,omitempty"`
	Name string `json:"name,omitempty"`
}

// Group is a heading and its items.
type Group struct {
	Heading string
	Items   []Item
}

// Item is one entry in a group: Code is drawn as code, such as a command's
// usage, and Text after it.
type Item struct {
	Code string
	Text string
}

// Button is one click on a message. Action says what it does, and Value is
// handed back with the click.
type Button struct {
	Action string
	Value  string
	Label  string
	// Danger draws it as a destructive action.
	Danger bool
}

// Field is one label and its value.
type Field struct {
	Label string
	Value string
}

// Card is one thing and how it is doing: an icon, its name and its state on
// one line, and its details under it.
type Card struct {
	Icon  string
	Title string
	State string
	Lines []string
}

// Plain is the message as one line of text, for notifications and for
// clients that draw no blocks.
func (m Message) Plain() string {
	switch {
	case m.Title != "" && len(m.Lines) > 0:
		return m.Title + ": " + m.Lines[0]
	case m.Title != "":
		return m.Title
	case len(m.Lines) > 0:
		return m.Lines[0]
	}

	return ""
}
