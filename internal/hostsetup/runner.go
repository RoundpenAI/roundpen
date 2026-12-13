package hostsetup

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"sync"
)

// Runner serializes Docker installations across setup plans.
type Runner struct {
	mu sync.Mutex
}

func NewRunner() *Runner { return &Runner{} }

// Run executes only a confirmed Docker installation. External browser
// configuration is always manual, regardless of host privileges.
func (r *Runner) Run(ctx context.Context, actionID string, priv Privilege, log io.Writer) error {
	if actionID != ActionInstallDocker {
		return fmt.Errorf("action %q cannot run automatically", actionID)
	}
	if priv != PrivilegeAuto {
		return fmt.Errorf("install_docker requires privilege=auto (use manual copy-paste flow)")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	command := commandFor(actionID)
	cmd := exec.CommandContext(ctx, "bash", "-c", command)
	if log == nil {
		log = io.Discard
	}
	cmd.Stdout = log
	cmd.Stderr = log
	fmt.Fprintf(log, "$ %s\n", command)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("install docker: %w", err)
	}
	return nil
}
