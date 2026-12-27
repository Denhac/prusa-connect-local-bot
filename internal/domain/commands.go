package domain

import (
	"context"
	"slices"
	"strings"
)

// Who is who may run a command.
type Who int

// The audiences, from the widest.
const (
	// Anyone in the workspace who is not refused as a guest.
	Anyone Who = iota
	// InBots is anyone who types it in the status channel, #bots. Only
	// members can see that channel, which is how printer status stays with
	// them.
	InBots
	// Admins are people linked to an admin account the server confirms.
	Admins
)

// Command is one word after /prusaconnect.
type Command struct {
	// Name is the word, in lower case.
	Name string
	// Usage is what follows the word, such as "[printer]", or empty.
	Usage string
	// Summary is one line for the help text.
	Summary string
	// Who may run it.
	Who Who
	// Group is the heading help lists it under.
	Group string
	// Aliases are other words for it. Help names them on its line, and lists
	// no line of their own.
	Aliases []string
	// Asks is what the menu asks before it runs the command, in the order
	// the words follow it. Nil runs it at once.
	Asks []Ask

	// run answers the command. One that answers through the UI itself returns
	// an empty message.
	run func(b *Bot, ctx context.Context, r Request, args []string, ui UI) Message
	// picked answers the command's own window of printers, whose callback is
	// the command's name and pickSuffix. Nil for a command with no such window.
	picked func(b *Bot, ctx context.Context, it Interaction, ui UI) Modal
	// confirmed goes on with what the command asked an admin with ask, once
	// they clicked its button. Nil for a command that asks nothing.
	confirmed func(b *Bot, ctx context.Context, admin string, c confirmation) Message
}

// What follows a command's name in the callback of its window of printers, and
// in the action of its button.
const (
	pickSuffix    = "-pick"
	confirmSuffix = "-confirm"
)

// needsAccounts is a command of the account half, which is off without the
// bot's sign-in to the printer server.
func (c Command) needsAccounts() bool { return c.Group == groupAccount || c.Group == groupAdmins }

// The account service's methods, as the table's functions.

func opens(f func(*AccountsService, context.Context, Request, UI)) func(*Bot, context.Context, Request, []string, UI) Message {
	return func(b *Bot, ctx context.Context, r Request, _ []string, ui UI) Message {
		f(b.cfg.Accounts, ctx, r, ui)

		return Message{}
	}
}

func answers(f func(*AccountsService, context.Context, Request, []string) Message) func(*Bot, context.Context, Request, []string, UI) Message {
	return func(b *Bot, ctx context.Context, r Request, args []string, _ UI) Message {
		return f(b.cfg.Accounts, ctx, r, args)
	}
}

func talks(f func(*AccountsService, context.Context, Request, []string, UI) Message) func(*Bot, context.Context, Request, []string, UI) Message {
	return func(b *Bot, ctx context.Context, r Request, args []string, ui UI) Message {
		return f(b.cfg.Accounts, ctx, r, args, ui)
	}
}

func confirms(f func(*AccountsService, context.Context, string, confirmation) Message) func(*Bot, context.Context, string, confirmation) Message {
	return func(b *Bot, ctx context.Context, admin string, c confirmation) Message {
		return f(b.cfg.Accounts, ctx, admin, c)
	}
}

// Ask is one thing the menu asks for a command.
type Ask struct {
	// ID names the field in the window.
	ID string
	// Kind is what is asked.
	Kind AskKind
	// Label and Hint are what the window says about it.
	Label string
	Hint  string
	// Choices are the answers to an AskOne, with the word each one adds.
	Choices []Choice
	// Optional lets it be left empty.
	Optional bool
}

// AskKind is the shape of an Ask.
type AskKind int

// The kinds.
const (
	// AskPerson is a Slack user to pick, or a username or member code to type.
	AskPerson AskKind = iota
	// AskText is words to type.
	AskText
	// AskOne is one of the Choices.
	AskOne
)

// SlashCommand is the command people type in Slack.
const SlashCommand = "/prusaconnect"

// The headings of the help text, in its order.
const (
	groupPrinters = "Printers (in #bots)"
	groupAccount  = "Your account on the printer server"
	groupAdmins   = "Admins"
	groupBot      = "This bot"
)

// Commands is every command, in the order help lists them. It is the one list:
// help, the menu, what a command does and what its window and button go on to
// do all come from it.
func Commands() []Command {
	const who = "<@user|username|member code>"

	person := []Ask{{ID: "who", Kind: AskPerson, Label: "Who"}}

	return []Command{
		{Name: "status", Summary: "See what printers are doing, or post it in #bots with camera pictures.", Who: InBots, Group: groupPrinters,
			run: (*Bot).status, picked: (*Bot).statusPicked},
		{Name: "jobs", Summary: "Choose printers and see their last prints.", Who: InBots, Group: groupPrinters,
			run: (*Bot).jobs, picked: (*Bot).jobsPicked},
		{Name: "signup", Summary: "Make your account (denhac members with 3D Printer User).", Who: Anyone, Group: groupAccount,
			run: opens((*AccountsService).Signup)},
		{Name: "password", Summary: "Set a new password on your account.", Who: Anyone, Group: groupAccount,
			run: opens((*AccountsService).Password)},
		{Name: "whoami", Summary: "What the bot knows about you. It reads your member page again, so a new authorization counts at once.", Who: Anyone, Group: groupAccount,
			Aliases: []string{"refresh"}, run: answers((*AccountsService).WhoAmI)},
		{Name: "link", Usage: "[code]", Summary: "Link your Slack user to an account you already have.", Who: Anyone, Group: groupAccount,
			Asks: []Ask{{ID: "code", Kind: AskText, Label: "Code", Optional: true,
				Hint: "Leave it empty to get the address to open. Type the code that page shows you to finish."}},
			run: talks((*AccountsService).Link)},
		{Name: "suspend", Usage: "[@user|username|member code] [reason]", Summary: "Turn an account off until an admin lifts it. Alone, lists the suspensions.", Who: Admins, Group: groupAdmins,
			Asks: []Ask{
				{ID: "who", Kind: AskPerson, Label: "Who", Optional: true, Hint: "Leave it empty to list the suspensions."},
				{ID: "reason", Kind: AskText, Label: "Reason", Optional: true, Hint: "Kept with the suspension, for the other admins."},
			},
			run: answers((*AccountsService).Suspend), confirmed: confirms((*AccountsService).suspend)},
		{Name: "unsuspend", Usage: who, Summary: "Lift a suspension.", Who: Admins, Group: groupAdmins, Asks: person,
			run: answers((*AccountsService).Unsuspend), confirmed: confirms((*AccountsService).unsuspend)},
		{Name: "lookup", Usage: who, Summary: "Which member code, Slack user and account belong together.", Who: Admins, Group: groupAdmins, Asks: person,
			run: answers((*AccountsService).Lookup)},
		{Name: "admin", Usage: who, Summary: "Make a member's account an admin.", Who: Admins, Group: groupAdmins, Asks: person,
			run: answers((*AccountsService).MakeAdmin), confirmed: confirms((*AccountsService).makeAdmin)},
		{Name: "unadmin", Usage: who, Summary: "Take admin from an account the bot made an admin.", Who: Admins, Group: groupAdmins, Asks: person,
			run: answers((*AccountsService).Unadmin), confirmed: confirms((*AccountsService).unadmin)},
		{Name: "lock", Usage: "[printer] [reason]", Summary: "Lock printers so only admins can use them, for a class or maintenance. Alone, opens a window to choose them.", Who: Admins, Group: groupAdmins,
			run: (*Bot).lock, picked: (*Bot).lockPicked, confirmed: (*Bot).lockConfirmed},
		{Name: "unlock", Usage: "[printer]", Summary: "Let members use a locked printer again. Alone, opens a window to choose from the locked ones.", Who: Admins, Group: groupAdmins,
			run: (*Bot).unlock, picked: (*Bot).unlockPicked, confirmed: (*Bot).unlockConfirmed},
		{Name: "backup", Usage: "[list]", Summary: "Back up the printer server: its settings, accounts and this bot's records, kept on the Pi. list shows the ones kept.", Who: Admins, Group: groupAdmins,
			Asks: []Ask{{ID: "what", Kind: AskOne, Label: "Backup", Choices: []Choice{
				{Value: "make", Label: "Make a backup now"},
				{Value: "list", Label: "List the backups kept"},
			}}},
			run: talks((*AccountsService).Backup)},
		{Name: "help", Summary: "This list.", Who: Anyone, Group: groupBot, run: (*Bot).help},
		{Name: "bot", Summary: "How the bot itself is doing.", Who: Anyone, Group: groupBot, run: (*Bot).about},
	}
}

// Lookup finds a command by its word or one of its aliases.
func Lookup(name string) (Command, bool) {
	for _, c := range Commands() {
		if c.Name == name || slices.Contains(c.Aliases, name) {
			return c, true
		}
	}

	return Command{}, false
}

// Parse splits the text typed after the slash command into the command's word
// and its arguments. No text at all is help; Bot answers it with the menu
// first.
func Parse(text string) (name string, args []string) {
	words := strings.Fields(text)
	if len(words) == 0 {
		return "help", nil
	}

	return strings.ToLower(words[0]), words[1:]
}

// Help is the help text, drawn from Commands and grouped by their headings.
// The admin commands are listed only for an admin.
func Help(admin bool) Message {
	var groups []Group

	for _, c := range Commands() {
		if c.Who == Admins && !admin {
			continue
		}

		usage := SlashCommand + " " + c.Name
		if c.Usage != "" {
			usage += " " + c.Usage
		}

		if len(groups) == 0 || groups[len(groups)-1].Heading != c.Group {
			groups = append(groups, Group{Heading: c.Group})
		}

		text := c.Summary
		if len(c.Aliases) > 0 {
			text += " Also: " + strings.Join(c.Aliases, ", ") + "."
		}

		last := &groups[len(groups)-1]
		last.Items = append(last.Items, Item{Code: usage, Text: text})
	}

	return Message{
		Title: "Printer bot",
		Lines: []string{
			"Type " + SlashCommand + " alone for a menu, or " + SlashCommand + " and a command. " +
				"Only you see the answers, unless a command says it posts.",
		},
		Groups: groups,
		Footer: "Built on Prusa Connect by Prusa Research.",
	}
}

// Unknown answers a word that is not a command.
func Unknown(name string) Message {
	return say(
		"There is no command \""+name+"\".",
		"Type "+SlashCommand+" help to see what this bot can do.",
	)
}

// say is a message of plain lines.
func say(lines ...string) Message { return Message{Lines: lines} }
