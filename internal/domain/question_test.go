package domain

import "testing"

func TestQuestion(t *testing.T) {
	cases := map[string]struct {
		d          *Dialog
		asks, help string
	}{
		"no dialog":          {nil, "", ""},
		"a dialog of no use": {&Dialog{}, "", ""},
		"its own title":      {&Dialog{Title: "Filament runout", Text: "Load it.", Code: "26829"}, "Filament runout", "https://prusa.io/26829"},
		"only a text":        {&Dialog{Text: "Load it."}, "Load it.", ""},
		"an MK4S code":       {&Dialog{Code: "26805"}, codeWords["805"], "https://prusa.io/26805"},
		"the same on an XL":  {&Dialog{Code: "17805"}, codeWords["805"], "https://prusa.io/17805"},
		"an unknown code":    {&Dialog{Code: "26999"}, "a question on its screen, code 26999", "https://prusa.io/26999"},
		// 04108 is the MMU's own error, not a printer's 108.
		"an MMU code": {&Dialog{Code: "04108"}, "a question on its screen, code 04108", "https://prusa.io/04108"},
		"not a code":  {&Dialog{Code: "x/../y"}, "a question on its screen, code x/../y", ""},
	}

	for name, c := range cases {
		if asks, help := c.d.Question(), c.d.Help(); asks != c.asks || help != c.help {
			t.Errorf("%s: asks %q with help %q, want %q and %q", name, asks, help, c.asks, c.help)
		}
	}
}
