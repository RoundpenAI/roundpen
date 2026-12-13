package settings_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/config"
	"github.com/RoundpenAI/roundpen/internal/settings"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

func testDB(t *testing.T) *storage.DB {
	t.Helper()
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("set DATABASE_URL or ROUNDPEN_TEST_DATABASE_URL")
	}
	ctx := context.Background()
	db, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.ExecContext(ctx, `DELETE FROM app_settings`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestBootstrapSeedsFromConfig(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := settings.NewStore(db.SQL)
	cfg := &config.Config{
		AllowPublicRegistration: true,
		DefaultImage:            "base",
		DefaultTTL:              45 * time.Minute,
		PreviewPublicURL:        "http://preview.test",
		PreviewTokenTTL:         10 * time.Minute,
		TemplateBuilder:         "kaniko",
		KanikoDestination:       "registry.test/tpl",
	}

	got, err := settings.Bootstrap(ctx, store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !got.AllowPublicRegistration || got.DefaultImage != "base" {
		t.Fatalf("seed mismatch: %+v", got)
	}
	if got.DefaultTtlSeconds != 2700 {
		t.Fatalf("ttl seconds: %d", got.DefaultTtlSeconds)
	}

	exists, err := store.Exists(ctx)
	if err != nil || !exists {
		t.Fatalf("exists=%v err=%v", exists, err)
	}
}

func TestBootstrapLoadsDBOverrides(t *testing.T) {
	ctx := context.Background()
	db := testDB(t)
	store := settings.NewStore(db.SQL)
	envCfg := &config.Config{
		DefaultImage:    "host",
		DefaultTTL:      30 * time.Minute,
		PreviewTokenTTL: 15 * time.Minute,
	}
	if _, err := settings.Bootstrap(ctx, store, envCfg); err != nil {
		t.Fatal(err)
	}

	dbCfg := &config.Config{
		DefaultImage:    "host",
		DefaultTTL:      30 * time.Minute,
		PreviewTokenTTL: 15 * time.Minute,
	}
	want := settings.AppSettings{
		DefaultImage:           "python",
		DefaultTtlSeconds:      1200,
		PreviewTokenTtlSeconds: 600,
		TemplateBuilder:        "docker",
	}
	if err := store.Upsert(ctx, want); err != nil {
		t.Fatal(err)
	}

	got, err := settings.Bootstrap(ctx, store, dbCfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.DefaultImage != "python" || got.DefaultTtlSeconds != 1200 {
		t.Fatalf("loaded: %+v", got)
	}
	if dbCfg.DefaultImage != "python" || dbCfg.DefaultTTL != 20*time.Minute {
		t.Fatalf("cfg not updated: image=%q ttl=%v", dbCfg.DefaultImage, dbCfg.DefaultTTL)
	}
}

func TestAppSettingsValidate(t *testing.T) {
	valid := settings.AppSettings{
		DefaultImage:           "host",
		DefaultTtlSeconds:      1800,
		PreviewTokenTtlSeconds: 900,
		TemplateBuilder:        "auto",
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (settings.AppSettings{}).Validate(); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestBootstrapMigratesOnlyBrowserSettings(t *testing.T) {
	ctx := t.Context()
	db := testDB(t)
	store := settings.NewStore(db.SQL)
	for _, url := range []string{"ws://browserless:3000?token=old", "malformed"} {
		saved := settings.AppSettings{CDPProvider: "docker", CDPEndpoint: url, DefaultImage: "existing", DefaultTtlSeconds: 720, PreviewTokenTtlSeconds: 180}
		if err := store.Upsert(ctx, saved); err != nil {
			t.Fatal(err)
		}
		cfg := &config.Config{DefaultImage: "from-environment"}
		got, err := settings.Bootstrap(ctx, store, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got.DefaultImage != "existing" || cfg.DefaultImage != "existing" || got.CDPProvider != "auto" {
			t.Fatal("legacy provider invalidated unrelated settings")
		}
		if url == "malformed" {
			if config.BrowserConfigured(cfg) {
				t.Fatal("invalid provider enabled")
			}
		} else if cfg.CDP.Endpoint != "ws://browserless:3000" || cfg.CDP.Token != "old" {
			t.Fatal("did not migrate inline browser token")
		}
	}
}
