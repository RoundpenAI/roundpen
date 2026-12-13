package workspace

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/google/uuid"
)

// UserWorkspaceID is a deterministic key for in-memory stores without
// account lifecycle management. PostgreSQL assigns users.workspace_id on
// insert so even re-registering an identical username gets a new directory.
func UserWorkspaceID(username string) string {
	digest := sha256.Sum256([]byte(username))
	return "user-" + hex.EncodeToString(digest[:])
}

// AgentSandboxID returns a fresh ID for one instance of the Agent slot.
// Deprecated: leave CreateRequest.ID empty so the sandbox manager allocates it.
func AgentSandboxID(_ string) string {
	return uuid.NewString()
}
