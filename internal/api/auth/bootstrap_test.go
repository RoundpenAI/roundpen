package auth

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/storage"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestBootstrapAdminPinsConfiguredPassword(t *testing.T) {
	ctx := context.Background()
	users := storage.NewMemoryUserStore()
	credFile := filepath.Join(t.TempDir(), "bootstrap-admin-credentials.txt")

	if err := BootstrapAdmin(ctx, users, "rp-test-key", "RoundpenAdmin1", credFile, true, quietLogger()); err != nil {
		t.Fatal(err)
	}
	admin, err := users.GetByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(admin.PasswordHash, "RoundpenAdmin1") {
		t.Fatal("configured password not applied on first boot")
	}

	changed, err := HashPassword("changedByOperator1")
	if err != nil {
		t.Fatal(err)
	}
	admin.PasswordHash = changed
	if err := users.Upsert(ctx, *admin); err != nil {
		t.Fatal(err)
	}
	if err := BootstrapAdmin(ctx, users, "rp-test-key", "RoundpenAdmin1", credFile, true, quietLogger()); err != nil {
		t.Fatal(err)
	}
	admin, err = users.GetByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(admin.PasswordHash, "RoundpenAdmin1") {
		t.Fatal("pinned password not restored on the next boot")
	}

	if b, err := os.ReadFile(credFile); err == nil && strings.Contains(string(b), "RoundpenAdmin1") {
		t.Fatalf("pinned password must not land in the credentials file: %q", string(b))
	}
}

func TestBootstrapAdminSetsConfiguredPasswordOnce(t *testing.T) {
	ctx := context.Background()
	users := storage.NewMemoryUserStore()
	credFile := filepath.Join(t.TempDir(), "creds.txt")
	const once = "SecureBootstrap1!"

	if err := BootstrapAdmin(ctx, users, "rp-test-key", once, credFile, false, quietLogger()); err != nil {
		t.Fatal(err)
	}
	admin, err := users.GetByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(admin.PasswordHash, once) {
		t.Fatal("configured password not applied on first boot")
	}

	changed, err := HashPassword("changedByOperator1")
	if err != nil {
		t.Fatal(err)
	}
	admin.PasswordHash = changed
	if err := users.Upsert(ctx, *admin); err != nil {
		t.Fatal(err)
	}
	if err := BootstrapAdmin(ctx, users, "rp-test-key", once, credFile, false, quietLogger()); err != nil {
		t.Fatal(err)
	}
	admin, err = users.GetByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(admin.PasswordHash, "changedByOperator1") {
		t.Fatal("without pin, a changed password must survive the next boot")
	}
}

func TestBootstrapAdminRejectsShortConfiguredPassword(t *testing.T) {
	ctx := context.Background()
	users := storage.NewMemoryUserStore()
	err := BootstrapAdmin(ctx, users, "rp-test-key", "short", filepath.Join(t.TempDir(), "creds.txt"), false, quietLogger())
	if err == nil {
		t.Fatal("expected an error for a password below the minimum length")
	}
}

func TestBootstrapAdminGeneratesPasswordWithoutConfig(t *testing.T) {
	ctx := context.Background()
	users := storage.NewMemoryUserStore()
	credFile := filepath.Join(t.TempDir(), "creds.txt")

	if err := BootstrapAdmin(ctx, users, "rp-test-key", "", credFile, false, quietLogger()); err != nil {
		t.Fatal(err)
	}
	admin, err := users.GetByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if admin.PasswordHash == "" {
		t.Fatal("expected a generated password hash")
	}
	b, err := os.ReadFile(credFile)
	if err != nil {
		t.Fatalf("credentials file: %v", err)
	}
	if !strings.Contains(string(b), "admin initial password: ") {
		t.Fatalf("generated password not recorded: %q", string(b))
	}
}

func TestBootstrapAdminRotatesPublishedDefault(t *testing.T) {
	ctx := context.Background()
	users := storage.NewMemoryUserStore()
	credFile := filepath.Join(t.TempDir(), "creds.txt")

	hash, err := HashPassword("RoundpenAdmin1")
	if err != nil {
		t.Fatal(err)
	}
	if err := users.Upsert(ctx, storage.User{
		Username:     "admin",
		Email:        "admin@example.com",
		APIKey:       "rp-test-key",
		Role:         storage.RoleAdmin,
		AuthProvider: "local",
		PasswordHash: hash,
	}); err != nil {
		t.Fatal(err)
	}

	// Leftover packaged env still naming the published default must not keep it.
	if err := BootstrapAdmin(ctx, users, "rp-test-key", "RoundpenAdmin1", credFile, false, quietLogger()); err != nil {
		t.Fatal(err)
	}
	admin, err := users.GetByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if CheckPassword(admin.PasswordHash, "RoundpenAdmin1") {
		t.Fatal("published default password must be rotated")
	}
	b, err := os.ReadFile(credFile)
	if err != nil {
		t.Fatalf("credentials file: %v", err)
	}
	if !strings.Contains(string(b), "admin initial password: ") {
		t.Fatalf("rotated password not recorded: %q", string(b))
	}
	if strings.Contains(string(b), "RoundpenAdmin1") {
		t.Fatalf("credentials file must not contain the published default: %q", string(b))
	}
}
