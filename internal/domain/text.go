package domain

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

// span says how long something took or will take, to the minute.
func span(d time.Duration) string {
	d = d.Round(time.Minute)

	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h %02d min", int(d.Hours()), int(d.Minutes())%60)
	}

	return fmt.Sprintf("%d days", int(d.Hours())/24)
}

// since says how long ago a moment was.
func since(now, then time.Time) string {
	if then.IsZero() {
		return "unknown"
	}

	return span(now.Sub(then))
}

// clock is a moment as a person at the space reads it.
func clock(t time.Time, now time.Time) string {
	t = t.Local()
	if y, m, d := t.Date(); y == now.Local().Year() && m == now.Local().Month() && d == now.Local().Day() {
		return t.Format("15:04")
	}

	return t.Format("2 Jan 15:04")
}

// outcomeIcon and outcomeVerb describe how a print ended.
func outcomeIcon(outcome string) string {
	switch outcome {
	case OutcomeFinished:
		return "✅"
	case OutcomeFailed:
		return "❌"
	case OutcomeCancelled:
		return "⏹"
	}

	return "❔"
}

func outcomeVerb(outcome string) string {
	switch outcome {
	case OutcomeFinished:
		return "finished"
	case OutcomeFailed:
		return "failed"
	case OutcomeCancelled:
		return "cancelled"
	}

	return "ended"
}

// fileName is a print's file, or a stand-in when the printer gave none.
func fileName(j Job) string {
	if j.File != "" {
		return j.File
	}

	return "a print"
}

// slicerTail is what PrusaSlicer puts after a model's name in a file's: the
// nozzle, the layer height, the materials, the printer and the time, as in
// bracket_0.4n_0.2mm_PLA_MK4S_1h5m.
var slicerTail = regexp.MustCompile(`^(.+?)_[\d.]+n_[\d.]+mm_.+_(\d+[dhms])+$`)

// maxGlanceName is about two lines on a phone.
const maxGlanceName = 60

// glanceName is a file's name for a glance: with no extension or slicer tail,
// and with the middle left out of a very long one, since copies of a model
// differ at the end.
func glanceName(file string) string {
	name := file

	for _, ext := range []string{".bgcode", ".gcode"} {
		if cut := len(name) - len(ext); cut > 0 && strings.EqualFold(name[cut:], ext) {
			name = name[:cut]
		}
	}

	if m := slicerTail.FindStringSubmatch(name); m != nil {
		name = m[1]
	}

	if r := []rune(name); len(r) > maxGlanceName {
		const end = 15

		name = string(r[:maxGlanceName-end-1]) + "…" + string(r[len(r)-end:])
	}

	return name
}

// took is how long an ended print ran: the printer's own count when it gave
// one, otherwise from start to end.
func took(j Job) time.Duration {
	if j.PrintedKnown {
		return j.Printed
	}

	if j.Ended.IsZero() || j.Started.IsZero() {
		return 0
	}

	return j.Ended.Sub(j.Started)
}

// stateLook is a printer's state as a dot and in words. Green is free, blue
// is working, and yellow waits for a person: a finished print is still on the
// bed. A state the bot does not know keeps the machine's own word.
func stateLook(p Printer) (icon, words string) {
	if !p.Connected {
		return "⚪", "Offline"
	}

	switch p.State {
	case "IDLE", "READY":
		icon = "🟢"
	case "PRINTING", "BUSY":
		icon = "🔵"
	case stateAttention:
		return "🟡", "Needs attention"
	case "PAUSED", "FINISHED", "STOPPED":
		icon = "🟡"
	case "ERROR":
		icon = "🔴"
	case "":
		return "⚪", "Online"
	default:
		icon = "⚪"
	}

	return icon, capitalize(strings.ToLower(p.State))
}

// bar draws a percentage as ten blocks.
func bar(percent float64) string {
	const blocks = 10

	full := min(max(int(percent/100*blocks+0.5), 0), blocks)

	return strings.Repeat("█", full) + strings.Repeat("░", blocks-full)
}

// Heaters are said when they are on, or still hot enough to burn a hand.
// Within atTarget degrees of its target, a heater is there.
const (
	stillHot = 50
	atTarget = 3
)

// heaters are a printer's nozzle and bed, or nothing when both are cold.
func heaters(p Printer) string {
	var parts []string

	for _, h := range []struct {
		name string
		temp Temp
	}{{"Nozzle", p.Nozzle}, {"Bed", p.Bed}} {
		if h.temp.Known && (h.temp.Target > 0 || h.temp.Now >= stillHot) {
			parts = append(parts, h.name+" "+temp(h.temp))
		}
	}

	return strings.Join(parts, " · ")
}

// temp reads a heater as "215 °C", or "180 → 215 °C" on its way to a target.
func temp(t Temp) string {
	if t.Target > 0 && math.Abs(t.Now-t.Target) > atTarget {
		return fmt.Sprintf("%.0f → %.0f °C", t.Now, t.Target)
	}

	return fmt.Sprintf("%.0f °C", t.Now)
}

// endLine is the reply that closes a print's thread.
func endLine(j Job) string {
	parts := []string{outcomeIcon(j.Outcome) + " " + capitalize(outcomeVerb(j.Outcome))}

	if d := took(j); d > 0 {
		if j.Outcome == OutcomeFinished {
			parts[0] += " in " + span(d)
		} else {
			parts[0] += " after " + span(d)
		}
	}

	if j.FilamentKnown && j.FilamentMM > 0 {
		parts = append(parts, fmt.Sprintf("%.1f m of filament", j.FilamentMM/1000))
	}

	return strings.Join(parts, " · ")
}

func capitalize(s string) string {
	if s == "" {
		return s
	}

	return strings.ToUpper(s[:1]) + s[1:]
}
