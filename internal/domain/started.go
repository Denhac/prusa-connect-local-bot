package domain

import (
	"context"
	"fmt"
)

// People names the person behind an account.
type People struct {
	// Members links accounts to chat users. Nil when account features are
	// off: then a person is named by the account alone.
	Members *AccountsService
	// Accounts reads an account's username, for one the bot links to nobody.
	Accounts interface {
		List(ctx context.Context) ([]Account, error)
	}
}

// Person is who an account belongs to: their chat user when the bot links the
// account to one, else the account's username. nil when there is no such
// account.
func (p People) Person(ctx context.Context, accountID string) (*Person, error) {
	if accountID == "" {
		return nil, nil
	}

	if p.Members != nil {
		if who, ok := p.Members.PersonOf(accountID); ok {
			return &who, nil
		}
	}

	if p.Accounts == nil {
		return nil, nil
	}

	accounts, err := p.Accounts.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("the accounts: %w", err)
	}

	for _, a := range accounts {
		if a.ID == accountID {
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
