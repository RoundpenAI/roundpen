package gitcred

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/workspace"
	"github.com/RoundpenAI/roundpen/internal/workspace/local"
	"github.com/RoundpenAI/roundpen/internal/workspace/sshfs"
)

// CleanLegacy runs before serving files or starting tools. Old account
// directories can outlive both the user and every sandbox record's soft delete.
// New accounts use account-<uuid> and never had credentials on disk.
func CleanLegacy(ctx context.Context, db *sql.DB, fs workspace.FS) error {
	rows, err := db.QueryContext(ctx, `
		SELECT DISTINCT workspace_id FROM sandboxes
		WHERE workspace_id ~ '^user-[a-z0-9-]{1,40}$' AND workspace_id <> id
			AND NOT EXISTS (SELECT FROM legacy_workspace_credentials_cleaned c
				WHERE c.workspace_id = sandboxes.workspace_id)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := cleanWorkspace(ctx, fs, id); err != nil {
			return fmt.Errorf("clean legacy credentials for workspace %s: %w", id, err)
		}
		_, err := db.ExecContext(ctx, `
			INSERT INTO legacy_workspace_credentials_cleaned (workspace_id)
			VALUES ($1) ON CONFLICT DO NOTHING`, id)
		if err != nil {
			return err
		}
	}
	return nil
}

func cleanWorkspace(ctx context.Context, fs workspace.FS, id string) error {
	// Never recursively remove an account directory or follow a user link.
	switch f := fs.(type) {
	case *local.FS:
		root, err := os.OpenRoot(f.Root)
		if err != nil {
			return err
		}
		defer root.Close()
		for _, base := range []string{"sandboxes/" + id + "/workspace/.roundpen", "workspaces/" + id + "/.roundpen"} {
			if err := cleanLocal(root, base); err != nil {
				return err
			}
		}
		return nil
	case *sshfs.FS:
		// Both paths are built by the server. Quote the configured root as well.
		quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
		_, err := f.Runner.Run(ctx, `set -eu
cd -- `+quote(f.Root)+`
clean_dir() (
	base=$(pwd -P)
	for dir do
		test ! -L "$dir"
		test -d "$dir" || exit 0
		cd -P -- "$dir"
		base="$base/$dir"
		test "$(pwd -P)" = "$base"
	done
	rm -f -- env
	test ! -L git
	if test -d git; then
		cd -P -- git
		test "$(pwd -P)" = "$base/git"
		rm -f -- credentials config env
	fi
)
clean_dir sandboxes `+quote(id)+` workspace .roundpen
clean_dir workspaces `+quote(id)+` .roundpen
`, nil)
		return err
	default:
		return fmt.Errorf("unsupported workspace filesystem")
	}
}

func cleanLocal(root *os.Root, base string) error {
	for _, dir := range strings.Split(base, "/") {
		fi, err := root.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("expected directory at %s", dir)
		}
		sub, err := root.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer sub.Close()
		root = sub
	}
	if err := root.Remove("env"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fi, err := root.Lstat("git")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("expected credential directory")
	}
	git, err := root.OpenRoot("git")
	if err != nil {
		return err
	}
	defer git.Close()
	for _, name := range []string{"credentials", "config", "env"} {
		if err := git.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
