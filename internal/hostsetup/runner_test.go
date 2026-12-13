package hostsetup

import (
	"context"
	"io"
	"testing"
)

func TestRunnerRejectsUnknownAction(t *testing.T) {
	r := NewRunner()
	err := r.Run(context.Background(), "nope", PrivilegeAuto, io.Discard)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestRunnerRejectsBrowserConfiguration(t *testing.T) {
	if err := NewRunner().Run(context.Background(), ActionConfigureBrowser, PrivilegeAuto, io.Discard); err == nil {
		t.Fatal("browser setup must never run automatically")
	}
}
