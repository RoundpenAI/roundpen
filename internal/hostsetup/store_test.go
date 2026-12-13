package hostsetup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCreatePlanEmptyWhenReady(t *testing.T) {
	svc := &Service{
		Facts: func() HostFacts {
			return HostFacts{DockerReady: true, BrowserConfigured: true}
		},
	}
	rec, err := svc.CreatePlan(context.Background(), "u", WizardContext{Preset: "code"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Actions) != 0 {
		t.Fatalf("want empty plan, got %#v", rec.Actions)
	}
}

func TestSensitiveManualStaysPendingManual(t *testing.T) {
	svc := &Service{
		Facts: func() HostFacts {
			return HostFacts{DockerReady: false}
		},
		Privilege: func() Privilege { return PrivilegeManual },
	}
	rec, err := svc.CreatePlan(context.Background(), "u", WizardContext{Preset: "code"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Actions) != 1 || rec.Actions[0].ActionID != ActionInstallDocker {
		t.Fatalf("%#v", rec.Actions)
	}
	if rec.Actions[0].Status != StatusPendingManual {
		t.Fatalf("status=%s", rec.Actions[0].Status)
	}
}

func TestSensitiveAutoConfirmRuns(t *testing.T) {
	// Stub bash so this test can never modify the host.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bash"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	svc := &Service{
		Facts: func() HostFacts {
			return HostFacts{DockerReady: false}
		},
		Privilege: func() Privilege { return PrivilegeAuto },
		Runner:    NewRunner(),
	}
	rec, err := svc.CreatePlan(context.Background(), "u", WizardContext{Preset: "code"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Actions[0].Status != StatusPendingConfirm {
		t.Fatalf("status=%s", rec.Actions[0].Status)
	}
	if _, err := svc.Confirm("u", rec.ID, ActionInstallDocker); err != nil {
		t.Fatal(err)
	}
	var st string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		got, err := svc.Get("u", rec.ID)
		if err != nil {
			t.Fatal(err)
		}
		st = got.Actions[0].Status
		if st == StatusFailed || st == StatusSucceeded {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st != StatusSucceeded {
		t.Fatalf("unexpected status after confirm: %s", st)
	}
}

func TestRecheckSucceedsWhenFactOK(t *testing.T) {
	ok := false
	svc := &Service{
		Facts: func() HostFacts {
			return HostFacts{DockerReady: ok}
		},
		Privilege: func() Privilege { return PrivilegeManual },
	}
	rec, err := svc.CreatePlan(context.Background(), "u", WizardContext{Preset: "code"})
	if err != nil {
		t.Fatal(err)
	}
	ok = true
	rec2, err := svc.Recheck("u", rec.ID, ActionInstallDocker)
	if err != nil {
		t.Fatal(err)
	}
	if rec2.Actions[0].Status != StatusSucceeded {
		t.Fatalf("status=%s", rec2.Actions[0].Status)
	}
}

func TestBrowserManualUntilConfigured(t *testing.T) {
	ready := false
	svc := &Service{
		Facts: func() HostFacts {
			return HostFacts{DockerReady: true, BrowserConfigured: ready}
		},
		Privilege: func() Privilege { return PrivilegeAuto },
		PlanLLM: func(context.Context, WizardContext, HostFacts) (Plan, error) {
			return Plan{Actions: []PlannedAction{
				{ID: ActionConfigureBrowser, Command: "install", Privilege: PrivilegeAuto},
				{ID: "install_browser"},
			}}, nil
		},
	}
	w := WizardContext{Preset: "code_browser"}
	rec, err := svc.CreatePlan(context.Background(), "u", w)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Actions) != 1 || rec.Actions[0].Status != StatusPendingManual || rec.Actions[0].Command != "" || rec.Actions[0].ActionID != ActionConfigureBrowser {
		t.Fatalf("unexpected browser actions: %+v", rec.Actions)
	}
	if _, err := svc.Confirm("u", rec.ID, ActionConfigureBrowser); err == nil {
		t.Fatal("manual action must not be confirmable")
	}
	got, err := svc.Recheck("u", rec.ID, ActionConfigureBrowser)
	if err != nil || got.Actions[0].Status != StatusPendingManual {
		t.Fatalf("before configuration: %+v %v", got, err)
	}
	ready = true
	got, err = svc.Recheck("u", rec.ID, ActionConfigureBrowser)
	if err != nil || got.Actions[0].Status != StatusSucceeded {
		t.Fatalf("after configuration: %+v %v", got, err)
	}
	got, err = svc.CreatePlan(context.Background(), "u", w)
	if err != nil || len(got.Actions) != 0 {
		t.Fatalf("configured service should not require setup: %+v %v", got, err)
	}
}
