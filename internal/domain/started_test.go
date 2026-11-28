package domain

import (
	"context"
	"errors"
	"testing"
)

// senders answers the account that sent each command.
type senders map[string]string

func (s senders) Sender(_ context.Context, id string) (string, error) {
	if id == "broken" {
		return "", errors.New("the server answered 500")
	}

	return s[id], nil
}

// TestStartedBy names a member and a linked admin by their Slack user, an
// account the bot links to nobody by its username, and nobody for a print no
// account started.
func TestStartedBy(t *testing.T) {
	w := newWorld(t)
	w.accounts.list = append(w.accounts.list, Account{ID: "m1", Username: "example", Role: RoleOperator},
		Account{ID: "hand1", Username: "byhand", Role: RoleOperator})
	w.svc.st.Members["ABCD"] = &MemberRecord{Slack: "U1", AccountID: "m1", Username: "example"}
	w.svc.st.Admins["UADMIN"] = &AdminLink{Subject: "user:admin1", Username: "boss"}

	s := Starters{
		Senders: senders{"c-member": "m1", "c-admin": "admin1", "c-hand": "hand1", "c-gone": "deleted1"},
		Members: w.svc, Accounts: w.accounts,
	}
	ctx := context.Background()

	for command, want := range map[string]*Person{
		"c-member": {Chat: "U1", Name: "example"},
		"c-admin":  {Chat: "UADMIN", Name: "boss"},
		"c-hand":   {Name: "byhand"},
		"c-gone":   nil,
		"c-token":  nil,
		"":         nil,
	} {
		got, err := s.StartedBy(ctx, command)
		if err != nil || (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Errorf("StartedBy(%q) = %+v, %v; want %+v", command, got, err, want)
		}
	}

	if _, err := s.StartedBy(ctx, "broken"); err == nil {
		t.Error("a server failure was not reported")
	}

	// With account features off, a person is named by the account alone.
	s.Members = nil
	if got, err := s.StartedBy(ctx, "c-member"); err != nil || got == nil || *got != (Person{Name: "example"}) {
		t.Errorf("without the account service: %+v, %v", got, err)
	}
}
