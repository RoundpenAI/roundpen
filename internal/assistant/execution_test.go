package assistant

import "testing"

func TestAssistantExecutionIdentity(t *testing.T) {
	if err := ValidateCreate(CreateInput{Name: "test", IdentityMode: IdentityIndependent}); err == nil {
		t.Fatal("unconnected independent identity accepted")
	}
	a := Assistant{UserID: "owner", Status: StatusActive, IdentityMode: IdentityProxyUser}
	if err := a.CanExecute("owner"); err != nil {
		t.Fatal(err)
	}
	if err := a.CanExecute("other"); err == nil {
		t.Fatal("foreign assistant accepted")
	}
	a.Status = StatusDisabled
	if err := a.CanExecute("owner"); err == nil {
		t.Fatal("disabled assistant accepted")
	}
	a.Status = StatusActive
	a.IdentityMode = IdentityIndependent
	if err := a.CanExecute("owner"); err == nil {
		t.Fatal("existing independent assistant silently inherited owner permissions")
	}
}
