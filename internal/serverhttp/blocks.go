package serverhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
)

// Blocks implements domain.Blocks over /api/v1/grants/device/{id}: the
// server's own deny on one printer, written device:<printer>#blocked@user:<id>.
//
// A block removes the whole role layer for that person on that printer,
// whatever role an org or a group gives them: they can neither see the printer
// nor send it a command, through the web app, an app token or a slicer. It
// confers nothing, so the bot's admin account may write it for anyone it
// outranks, which on the server includes other admins. So Block refuses an
// account that holds admin, and the bot's own.
type Blocks struct {
	session *Session
	bot     string
}

// NewBlocks writes blocks through a signed-in session. bot is the bot's own
// username.
func NewBlocks(s *Session, bot string) *Blocks { return &Blocks{session: s, bot: bot} }

const relBlocked = "blocked"

func grantsPath(printer string) string { return "/api/v1/grants/device/" + url.PathEscape(printer) }

// Blocked are the accounts, by id, that a block on the printer names. A block
// on anything but one account, such as a group, is not among them.
func (b *Blocks) Blocked(ctx context.Context, printer string) ([]string, error) {
	resp, err := b.session.Do(ctx, http.MethodGet, grantsPath(printer), nil, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, refusal("read a printer's grants", resp)
	}

	var list struct {
		Items []struct {
			Relation string `json:"relation"`
			Subject  string `json:"subject"`
		} `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("serverhttp: a printer's grants: %w", err)
	}

	var out []string

	for _, g := range list.Items {
		if id, ok := strings.CutPrefix(g.Subject, "user:"); ok && g.Relation == relBlocked && !strings.Contains(id, "#") {
			out = append(out, id)
		}
	}

	return out, nil
}

// Block writes a block on the printer for the account. It answers whether the
// server did not already hold it (201), and refuses an account that holds
// admin or is the bot's own.
func (b *Blocks) Block(ctx context.Context, printer string, a domain.Account) (bool, error) {
	if a.Role == domain.RoleAdmin || strings.EqualFold(a.Username, b.bot) || a.ID == "" {
		return false, domain.ErrAdminAccount
	}

	body, err := json.Marshal(map[string]string{"relation": relBlocked, "subject": "user:" + a.ID})
	if err != nil {
		return false, fmt.Errorf("serverhttp: %w", err)
	}

	resp, err := b.session.Do(ctx, http.MethodPost, grantsPath(printer), body, "application/json")
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusCreated:
		return true, nil
	case http.StatusOK:
		return false, nil // the server already held it
	}

	return false, refusal("block an account on a printer", resp)
}

// Unblock withdraws an account's block on the printer. One that is not there
// is not an error: the server answers 204 either way.
func (b *Blocks) Unblock(ctx context.Context, printer, id string) error {
	q := url.Values{"relation": {relBlocked}, "subject": {"user:" + id}}

	resp, err := b.session.Do(ctx, http.MethodDelete, grantsPath(printer)+"?"+q.Encode(), nil, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		return refusal("withdraw a block on a printer", resp)
	}

	return nil
}
