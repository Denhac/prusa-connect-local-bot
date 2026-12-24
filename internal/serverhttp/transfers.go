package serverhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
)

// Transfers implements domain.Transfers over GET /api/v1/transfers: the files
// on their way to any printer. Who began one is audit, and the server names
// them only to an account that holds view_audit on the printer, as an admin
// does, and only until the transfer ends.
type Transfers struct {
	session *Session
}

// NewTransfers reads the running transfers through a signed-in session.
func NewTransfers(s *Session) *Transfers { return &Transfers{session: s} }

// Running is every transfer that has not ended. By is empty for one a module
// or another server began on its own.
func (t *Transfers) Running(ctx context.Context) ([]domain.Transfer, error) {
	resp, err := t.session.Do(ctx, http.MethodGet, "/api/v1/transfers", nil, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, refusal("list the running transfers", resp)
	}

	var body struct {
		Items []struct {
			TransferID string `json:"transfer_id"`
			DeviceID   string `json:"device_id"`
			Path       string `json:"path"`
			StartedBy  string `json:"started_by"`
		} `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("serverhttp: the running transfers: %w", err)
	}

	out := make([]domain.Transfer, 0, len(body.Items))

	for _, item := range body.Items {
		if item.Path == "" {
			continue
		}

		sent := domain.Transfer{ID: item.TransferID, Device: item.DeviceID, Place: domain.PlaceOf(item.Path)}
		if account, isUser := strings.CutPrefix(item.StartedBy, principalUser+":"); isUser {
			sent.By = account
		}

		out = append(out, sent)
	}

	return out, nil
}
