package domain

import "regexp"

// printerCode is a Prusa code: two digits for the printer and three for what
// it says, which mean the same on every printer. An MMU's codes start with 04
// and are a list of their own, so codeWords does not read those.
var printerCode = regexp.MustCompile(`^\d{2}(\d{3})$`)

// codeWords says what the printer waits for, by the last three digits of its
// code. A printer sends the question on its screen as a code and no words.
// These are the ones that can stop a print, in this module's own words: Prusa's
// texts are under the GPL. A code that is not here is posted as its number,
// with the link to Prusa's page about it.
var codeWords = map[string]string{
	"101": "the filament is stuck: unload it and load it again",
	"108": "the filament is stuck: unload it and load it again",
	"109": "the steel sheet is not on the bed",
	"110": "its door is open",
	"124": "it lost a tool",
	"125": "it could not pick up a tool",
	"127": "it could not park a tool",
	"137": "it lost a tool",
	"138": "it could not pick up a tool",
	"139": "it could not park a tool",
	"534": "the file on its USB drive is damaged",
	"801": "its calibrations and tests are not finished",
	"803": "the file may not suit this printer",
	"804": "no filament is loaded",
	"805": "the filament this file needs is not loaded, or is of another type",
	"806": "filament is already loaded: unload it, or print with it",
	"807": "it cannot read the file",
	"808": "the bed cooled down in a power cut: check that the print still sticks to it",
	"809": "it crashed into something, or a motor slipped",
	"810": "it crashed into something, or a motor slipped",
	"811": "it keeps crashing into something",
	"812": "it cannot find its home position",
	"813": "the toolchanger has a problem: park all the tools",
	"814": "it asks which tool prints which filament",
	"816": "the print fan is not turning",
	"817": "it turned the heaters off after waiting 30 minutes",
	"818": "its temperature reading looks wrong",
	"819": "it turned the heaters off after waiting 30 minutes",
	"821": "it cannot read the file or the USB drive",
	"824": "the file is reaching it too slowly",
	"828": "the hotend fan is not turning",
	"829": "the filament has to be replaced",
	"833": "leveling the bed failed",
	"834": "cleaning the nozzle failed",
	"835": "somebody paused it at its screen",
	"836": "loading the filament took too long",
	"850": "its nozzle cleaner is full",
	"854": "the filament does not suit this printer's hardware",
}

// Question is what the printer asks, on one line: its own words when it sent
// some, else what its code means. It is "" when the printer said neither.
func (d *Dialog) Question() string {
	switch {
	case d == nil:
		return ""
	case d.Title != "":
		return d.Title
	case d.Text != "":
		return d.Text
	case d.Code == "":
		return ""
	}

	if code := printerCode.FindStringSubmatch(d.Code); code != nil && d.Code[:2] != "04" && codeWords[code[1]] != "" {
		return codeWords[code[1]]
	}

	return "a question on its screen, code " + d.Code
}

// Help is Prusa's page about the question, or "" when it has no code.
func (d *Dialog) Help() string {
	if d == nil || !printerCode.MatchString(d.Code) {
		return ""
	}

	return "https://prusa.io/" + d.Code
}
