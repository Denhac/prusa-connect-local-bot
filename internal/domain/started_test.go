package domain

import (
	"context"
	"errors"
	"testing"
)

// TestPerson names a member and a linked admin by their Slack user, an account
// the bot links to nobody by its username, and nobody for an account that is
// gone.
func TestPerson(t *testing.T) {
	w := newWorld(t)
	w.accounts.list = append(w.accounts.list, Account{ID: "m1", Username: "example", Role: RoleOperator},
		Account{ID: "hand1", Username: "byhand", Role: RoleOperator})
	w.svc.st.Members["ABCD"] = &MemberRecord{Slack: "U1", AccountID: "m1", Username: "example"}
	w.svc.st.Admins["UADMIN"] = &AdminLink{Subject: "user:admin1", Username: "boss"}

	w.svc.publish()

	p := People{Members: w.svc, Accounts: w.accounts}
	ctx := context.Background()

	for account, want := range map[string]*Person{
		"m1":       {Chat: "U1", Name: "example"},
		"admin1":   {Chat: "UADMIN", Name: "boss"},
		"hand1":    {Name: "byhand"},
		"deleted1": nil,
		"":         nil,
	} {
		got, err := p.Person(ctx, account)
		if err != nil || (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Errorf("Person(%q) = %+v, %v; want %+v", account, got, err, want)
		}
	}

	// With account features off, a person is named by the account alone.
	p.Members = nil
	if got, err := p.Person(ctx, "m1"); err != nil || got == nil || *got != (Person{Name: "example"}) {
		t.Errorf("without the account service: %+v, %v", got, err)
	}

	w.accounts.listErr = errors.New("the server answered 500")
	if _, err := p.Person(ctx, "m1"); err == nil {
		t.Error("a server failure was not reported")
	}
}
