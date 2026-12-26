package serverhttp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/denhac/prusa-connect-local-bot/internal/domain"
)

// Backups implements domain.Backups over /api/v1/server/backups: the server's
// own consistent backup of its configuration, its databases (the accounts
// among them) and every module's data directory, this bot's state file
// included. The server keeps them beside its configuration on the Pi.
type Backups struct {
	session   *Session
	lookAgain time.Duration
}

const backupsPath = "/api/v1/server/backups"

// NewBackups reads and makes the server's backups through a signed-in session.
func NewBackups(s *Session) *Backups { return &Backups{session: s, lookAgain: lookAgain} }

type manifest struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Files     []struct {
		Size int64 `json:"size"`
	} `json:"files"`
}

func (m manifest) domain() domain.Backup {
	b := domain.Backup{ID: m.ID, Created: m.CreatedAt, Files: len(m.Files)}
	for _, f := range m.Files {
		b.Size += f.Size
	}

	return b
}

// lookAgain is how often Create looks for a backup whose answer was lost.
const lookAgain = 10 * time.Second

// Create makes a backup and answers it once the server has verified it, which
// takes minutes when the server keeps a long print history. ctx bounds it.
//
// Beta.4 closes a connection it has not answered within 60 s, though the
// backup may finish. So when no answer comes, Create looks for a backup that
// was not there before: the server lists only finished ones.
func (b *Backups) Create(ctx context.Context) (domain.Backup, error) {
	before, err := b.List(ctx)
	if err != nil {
		return domain.Backup{}, err
	}

	resp, err := b.session.DoSlow(ctx, http.MethodPost, backupsPath, nil, "application/json")
	if err != nil {
		return b.lookFor(ctx, before, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusCreated, http.StatusOK:
	case http.StatusNotFound:
		return domain.Backup{}, domain.ErrBackupsOff
	default:
		return domain.Backup{}, backupRefusal(resp)
	}

	var m manifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&m); err != nil {
		return b.lookFor(ctx, before, fmt.Errorf("serverhttp: the backup: %w", err))
	}

	return m.domain(), nil
}

// lookFor waits for a backup that is not among those before, after lost, the
// error that took the answer away. It gives up with that error when ctx ends
// or the server does not list its backups.
func (b *Backups) lookFor(ctx context.Context, before []domain.Backup, lost error) (domain.Backup, error) {
	known := map[string]bool{}
	for _, kept := range before {
		known[kept.ID] = true
	}

	for {
		list, err := b.List(ctx)
		if err != nil {
			return domain.Backup{}, lost
		}

		for _, kept := range list {
			if !known[kept.ID] {
				return kept, nil
			}
		}

		select {
		case <-ctx.Done():
			return domain.Backup{}, lost
		case <-time.After(b.lookAgain):
		}
	}
}

// backupRefusal is the server's refusal to make a backup. Its own time limit
// (core.api.request_timeout) shows as a 504, or as a conflict whose detail
// ends in Go's words for it when it ran out while the copy was checked.
func backupRefusal(resp *http.Response) error {
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}

	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&p) // not a problem document: neither

	err := fmt.Errorf("serverhttp: make a backup: the server answered %s %s", resp.Status, p.Code)
	if resp.StatusCode == http.StatusGatewayTimeout || strings.Contains(p.Detail, context.DeadlineExceeded.Error()) {
		return fmt.Errorf("%w: %w", domain.ErrBackupTooSlow, err)
	}

	return err
}

// List is the backups the server keeps, as it answers them.
func (b *Backups) List(ctx context.Context) ([]domain.Backup, error) {
	resp, err := b.session.Do(ctx, http.MethodGet, backupsPath, nil, "application/json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, domain.ErrBackupsOff
	default:
		return nil, refusal("list the backups", resp)
	}

	var list []manifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("serverhttp: the backups: %w", err)
	}

	out := make([]domain.Backup, 0, len(list))
	for _, m := range list {
		out = append(out, m.domain())
	}

	return out, nil
}
