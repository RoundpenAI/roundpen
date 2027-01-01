package storage_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/RoundpenAI/roundpen/internal/llmgw"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

// testDSN returns the integration database URL, or "" when the suite is
// running without one.
func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("ROUNDPEN_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		t.Skip("set DATABASE_URL or ROUNDPEN_TEST_DATABASE_URL")
	}
	return dsn
}

// scratchDB creates a throwaway database and returns a connection to it. It
// is dropped when the test finishes, so migrations can be exercised from an
// empty schema — the state a first boot and an upgrade both start from.
func scratchDB(t *testing.T, dsn, suffix string) *storage.DB {
	t.Helper()
	ctx := context.Background()
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := fmt.Sprintf("roundpen_mig_%s_%d", suffix, time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, `CREATE DATABASE `+name); err != nil {
		t.Skipf("cannot create a scratch database (%v); grant CREATEDB to run this test", err)
	}
	db, err := storage.OpenPostgres(ctx, swapDatabase(dsn, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Close()
		if conn, err := sql.Open("pgx", dsn); err == nil {
			defer conn.Close()
			_, _ = conn.ExecContext(context.Background(), `DROP DATABASE IF EXISTS `+name)
		}
	})
	return db
}

// swapDatabase replaces the database name in a postgres URL.
func swapDatabase(dsn, name string) string {
	if i := strings.LastIndex(dsn, "/"); i >= 0 {
		rest := dsn[i+1:]
		if q := strings.IndexAny(rest, "?"); q >= 0 {
			return dsn[:i+1] + name + rest[q:]
		}
		return dsn[:i+1] + name
	}
	return dsn
}

// TestMigrateOnEmptyDatabase is the first-boot path: the schema must apply to
// a database that has nothing in it, including the step that copies per-user
// proxy selections out of columns that do not exist yet.
func TestMigrateOnEmptyDatabase(t *testing.T) {
	db := scratchDB(t, testDSN(t), "empty")
	if err := db.MigrateEmbedded(context.Background()); err != nil {
		t.Fatalf("migrate on an empty database: %v", err)
	}
	var tables int
	if err := db.SQL.QueryRowContext(context.Background(), `SELECT count(*) FROM information_schema.tables
		WHERE table_name IN ('setting_items','setting_bindings','users')`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 3 {
		t.Fatalf("expected the core tables, got %d", tables)
	}
}

// TestMigrateFromPreItemsSchema is the upgrade path: a database created before
// the multi-item rework keeps its per-user proxy selections, which must land in
// setting_bindings, and loses the retired columns and table.
func TestMigrateFromPreItemsSchema(t *testing.T) {
	ctx := context.Background()
	db := scratchDB(t, testDSN(t), "preitems")
	// Verbatim users DDL from the release that predates the rework.
	legacy := []string{
		`CREATE TABLE users (
			username        TEXT PRIMARY KEY,
			email           TEXT NOT NULL DEFAULT '',
			fullname        TEXT NOT NULL DEFAULT '',
			org_name        TEXT NOT NULL DEFAULT '',
			api_key         TEXT NOT NULL,
			role            TEXT NOT NULL DEFAULT 'user',
			password_hash   TEXT,
			auth_provider   TEXT NOT NULL DEFAULT 'local',
			model_source    TEXT NOT NULL DEFAULT 'gateway',
			agent_proxy     TEXT NOT NULL DEFAULT '',
			browser_proxy   TEXT NOT NULL DEFAULT '',
			created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`INSERT INTO users (username, api_key, agent_proxy, browser_proxy) VALUES ('bob', 'rp-test', 'us', 'jp')`,
		`CREATE TABLE llmgw_upstreams (provider TEXT PRIMARY KEY, base_url TEXT NOT NULL, api_key TEXT NOT NULL)`,
	}
	for _, stmt := range legacy {
		if _, err := db.SQL.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed legacy schema: %v", err)
		}
	}
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatalf("migrate a pre-items database: %v", err)
	}

	var slot, itemID string
	if err := db.SQL.QueryRowContext(ctx,
		`SELECT slot, item_id FROM setting_bindings WHERE scope='user:bob' AND slot='proxy.agent'`).
		Scan(&slot, &itemID); err != nil {
		t.Fatalf("copied binding: %v", err)
	}
	if itemID != "us" {
		t.Fatalf("agent proxy binding = %q", itemID)
	}
	if err := db.SQL.QueryRowContext(ctx,
		`SELECT item_id FROM setting_bindings WHERE scope='user:bob' AND slot='proxy.browser'`).
		Scan(&itemID); err != nil || itemID != "jp" {
		t.Fatalf("browser proxy binding = %q err=%v", itemID, err)
	}

	var cols int
	if err := db.SQL.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name='users' AND column_name IN ('agent_proxy','browser_proxy')`).Scan(&cols); err != nil {
		t.Fatal(err)
	}
	if cols != 0 {
		t.Fatalf("users still has %d proxy columns", cols)
	}
	var upstreams string
	if err := db.SQL.QueryRowContext(ctx, `SELECT coalesce(to_regclass('llmgw_upstreams')::text,'')`).Scan(&upstreams); err != nil {
		t.Fatal(err)
	}
	if upstreams != "" {
		t.Fatalf("llmgw_upstreams still exists: %s", upstreams)
	}
}

func TestMigrateRunAnswerStatus(t *testing.T) {
	ctx := t.Context()
	db := scratchDB(t, testDSN(t), "answer")
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := db.SQL.ExecContext(ctx, `
INSERT INTO users(username,api_key) VALUES ('tester','test');
INSERT INTO agent_sessions(id,user_id) VALUES ('s','tester');
INSERT INTO agent_runs(id,session_id,ordinal,status) VALUES ('a','s',1,'finished'),('b','s',2,'finished'),('c','s',3,'finished'),('d','s',4,'cancelled');
INSERT INTO agent_messages(id,session_id,run_id,role,content,meta,created_at)
SELECT id,'s',id,'user','ask',null,now() FROM agent_runs;
INSERT INTO agent_messages(id,session_id,run_id,role,content,meta,created_at) VALUES
 ('a1','s','a','assistant','(no response)','{"type":"assistant"}',now()),
 ('b1','s','b','assistant','检查🔍','{"type":"assistant","answerStart":3}',now()),
 ('c1','s','c','assistant','(no response)','{"type":"assistant"}',now()),
 ('c2','s','c','user','next','{"type":"follow_up"}',now()+interval '1 second'),
 ('c3','s','c','assistant','ok','{"type":"assistant"}',now()+interval '2 seconds'),
 ('d1','s','d','assistant','(no response)','{"type":"assistant"}',now());
UPDATE schema_migrations SET hash='old' WHERE id='embedded';
`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	var statuses string
	if err := db.SQL.QueryRowContext(ctx, "SELECT string_agg(status,',' ORDER BY ordinal) FROM agent_runs").Scan(&statuses); err != nil || statuses != "review,review,finished,cancelled" {
		t.Fatalf("%v %s", err, statuses)
	}
}

func TestMigrateRoutineNotices(t *testing.T) {
	ctx := t.Context()
	db := scratchDB(t, testDSN(t), "notices")
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := db.SQL.ExecContext(ctx, `
INSERT INTO users(username,api_key) VALUES ('owner','test');
INSERT INTO assistants(id,user_id,name) VALUES ('a','owner','test');
INSERT INTO agent_sessions(id,user_id,assistant_id) VALUES ('src','owner','a'),('later','owner','a');
ALTER TABLE routines DROP COLUMN consecutive_failures;
INSERT INTO routines(id,key,user_id,assignee_assistant_id,created_by_session_id,title,autonomy,cron,timezone)
    VALUES ('r','RTN-3','owner','a','src','Check site','read','0 * * * *','UTC');
INSERT INTO routine_runs(id,key,routine_id,user_id,assistant_id,status,scheduled_at,finished_at,summary)
    VALUES ('x','RUN-31','r','owner','a','failed',now(),now(),'unavailable');
INSERT INTO agent_messages(id,session_id,role,content,created_at) VALUES
    ('ok','src','assistant','RTN-3 RUN-31（failed）：unavailable',now()),
    ('wrong','later','assistant','RTN-3 RUN-31（failed）：unavailable',now()),
    ('person','later','user','RTN-3 RUN-31（failed）：unavailable',now()),
    ('reply','later','assistant','RTN-3 RUN-31（failed）：unavailable',now()+interval '1 hour');
UPDATE schema_migrations SET hash='old' WHERE id='embedded';`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	var roles string
	err = db.SQL.QueryRowContext(ctx, `SELECT string_agg(role||'/'||coalesce(meta->>'type',''),',' ORDER BY id)
		FROM agent_messages WHERE (SELECT consecutive_failures FROM routines WHERE id='r')=0`).Scan(&roles)
	if err != nil || roles != "event/routine_result,user/,assistant/,event/routine_misrouted" {
		t.Fatalf("%v %s", err, roles)
	}
}

func TestMigrateGatewayUsageColumns(t *testing.T) {
	ctx := t.Context()
	db := scratchDB(t, testDSN(t), "relay")
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := db.SQL.ExecContext(ctx, `
ALTER TABLE llmgw_transactions DROP COLUMN user_id, DROP COLUMN prompt_tokens,
    DROP COLUMN completion_tokens, DROP COLUMN total_tokens;
INSERT INTO llmgw_transactions(request_id,provider,method,path,status_code,created_at)
    VALUES ('older','test','POST','/test',200,now()-interval '1 hour');
UPDATE schema_migrations SET hash='old' WHERE id='embedded';`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateEmbedded(ctx); err != nil {
		t.Fatal(err)
	}
	store := llmgw.NewStore(db, nil)
	tx := llmgw.Transaction{
		RequestID: "after", Provider: "test", Method: "POST", Path: "/test", StatusCode: 200,
		UserID: "owner", PromptTokens: 12, CompletionTokens: 5, TotalTokens: 17, CreatedAt: time.Now(),
	}
	if err := store.InsertTransaction(ctx, tx, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ListTransactions(ctx, llmgw.ListOptions{Provider: "test"})
	if err != nil || len(rows) != 2 || rows[0].UserID != "owner" || rows[0].PromptTokens != 12 ||
		rows[0].CompletionTokens != 5 || rows[0].TotalTokens != 17 || rows[1].RequestID != "older" ||
		rows[1].TotalTokens != 0 || rows[1].UserID != "" {
		t.Fatalf("gateway transactions after upgrade: %+v err=%v", rows, err)
	}
}
