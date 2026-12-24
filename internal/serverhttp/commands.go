package serverhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
)

// Commands implements domain.Senders over /api/v1/commands/{id}: the server's
// record of one instruction it sent a printer. Who authorized it is audit, and
// the server names them only to an account that holds view_audit on the
// printer, as an admin does.
type Commands struct {
	session *Session
}

// NewCommands reads command records through a signed-in session.
func NewCommands(s *Session) *Commands { return &Commands{session: s} }

// principalUser is the auth_type of a person who signs in to the server.
const principalUser = "user"

// Instruction reads one record. Its Account is "" when the record names none,
// or names something other than an account.
func (c *Commands) Instruction(ctx context.Context, commandID string) (domain.Instruction, error) {
	resp, err := c.session.Do(ctx, http.MethodGet, "/api/v1/commands/"+url.PathEscape(commandID), nil, "application/json")
	if err != nil {
		return domain.Instruction{}, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusNotImplemented:
		return domain.Instruction{}, nil // no such record, or the server keeps no command history
	default:
		return domain.Instruction{}, refusal("read a command", resp)
	}

	var record struct {
		AuthType       string    `json:"auth_type"`
		AuthID         string    `json:"auth_id"`
		Requested      time.Time `json:"requested_at"`
		Status         string    `json:"status"`
		OutcomeUnknown bool      `json:"outcome_unknown"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&record); err != nil {
		return domain.Instruction{}, fmt.Errorf("serverhttp: the command: %w", err)
	}

	out := domain.Instruction{Requested: record.Requested}

	// A command that timed out, or whose outcome nobody saw, may have been
	// carried out all the same.
	switch record.Status {
	case "refused", "unauthorized":
		out.Refused = true
	case "failed":
		out.Refused = !record.OutcomeUnknown
	}

	if record.AuthType == principalUser {
		out.Account = record.AuthID
	}

	return out, nil
}
