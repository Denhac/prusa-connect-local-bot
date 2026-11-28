package domain

import (
	"context"
	"fmt"
)

// Starters names who started a print. The server records which account sent
// each instruction, and a print started through the server carries the id of
// the instruction that started it (docs/design.md, "Who started a print").
type Starters struct {
	Senders Senders
	// Members links accounts to chat users. Nil when account features are
	// off: then a print names only the account.
	Members *AccountsService
	// Accounts reads an account's username, for one the bot links to nobody.
	Accounts interface {
		List(ctx context.Context) ([]Account, error)
	}
}

// StartedBy is who sent the instruction: their chat user when the bot links
// the account to one, else the account's username. nil when no account sent
// it or the account is gone.
func (s Starters) StartedBy(ctx context.Context, commandID string) (*Person, error) {
	if commandID == "" || s.Senders == nil {
		return nil, nil
	}

	id, err := s.Senders.Sender(ctx, commandID)
	if err != nil {
		return nil, fmt.Errorf("who sent %s: %w", commandID, err)
	}

	if id == "" {
		return nil, nil
	}

	if s.Members != nil {
		if who, ok := s.Members.PersonOf(id); ok {
			return &who, nil
		}
	}

	if s.Accounts == nil {
		return nil, nil
	}

	accounts, err := s.Accounts.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("the accounts: %w", err)
	}

	for _, a := range accounts {
		if a.ID == id {
			return &Person{Name: a.Username}, nil
		}
	}

	return nil, nil
}

// PersonOf is who an account belongs to, by the bot's records: the member it
// made or claimed it for, or the admin who linked it.
func (s *AccountsService) PersonOf(accountID string) (Person, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, rec := range s.st.Members {
		if rec.AccountID == accountID && rec.Slack != "" {
			return Person{Chat: rec.Slack, Name: rec.Username}, true
		}
	}

	subject := Account{ID: accountID}.Subject()

	for slack, link := range s.st.Admins {
		if link.Subject == subject {
			return Person{Chat: slack, Name: link.Username}, true
		}
	}

	return Person{}, false
}
