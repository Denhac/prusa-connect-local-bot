package serverhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

// Sender is the account that authorized an instruction, or "" when the
// record names none or names something other than an account.
func (c *Commands) Sender(ctx context.Context, commandID string) (string, error) {
	resp, err := c.session.Do(ctx, http.MethodGet, "/api/v1/commands/"+url.PathEscape(commandID), nil, "application/json")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusNotImplemented:
		return "", nil // no such record, or the server keeps no command history
	default:
		return "", refusal("read a command", resp)
	}

	var record struct {
		AuthType string `json:"auth_type"`
		AuthID   string `json:"auth_id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&record); err != nil {
		return "", fmt.Errorf("serverhttp: the command: %w", err)
	}

	if record.AuthType != principalUser {
		return "", nil
	}

	return record.AuthID, nil
}
