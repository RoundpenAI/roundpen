package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/storage"
	"github.com/RoundpenAI/roundpen/internal/template"
)

func withAdmin(req *http.Request) *http.Request {
	return req.WithContext(auth.WithUser(req.Context(), &storage.User{
		Username: "admin",
		Role:     storage.RoleAdmin,
	}))
}

func testTemplateService(t *testing.T) (*template.Service, func()) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ROUNDPEN_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("set ROUNDPEN_TEST_DATABASE_URL (make dev configures roundpen_test)")
	}
	ctx := context.Background()
	db, err := storage.OpenPostgres(ctx, dsn)
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	if err := db.MigrateEmbedded(ctx); err != nil {
		_ = db.Close()
		t.Fatalf("migrate: %v", err)
	}
	store := template.NewStore(db.SQL)
	svc := template.NewService(store, "ghcr.io/roundpenai/code-agent:0.1.0")
	if err := svc.Seed(ctx, "docker"); err != nil {
		_ = db.Close()
		t.Fatalf("seed: %v", err)
	}
	return svc, func() { _ = db.Close() }
}

func TestHandler_listTemplates(t *testing.T) {
	tplSvc, cleanup := testTemplateService(t)
	defer cleanup()

	mux := http.NewServeMux()
	(&Handler{Templates: tplSvc}).Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/v1/templates", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var list []templateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) < 4 {
		t.Fatalf("expected seeded templates, got %d", len(list))
	}
}

func TestHandler_createTemplateV3(t *testing.T) {
	tplSvc, cleanup := testTemplateService(t)
	defer cleanup()

	mux := http.NewServeMux()
	(&Handler{Templates: tplSvc}).Mount(mux)

	name := fmt.Sprintf("http-tpl-%s", uuid.NewString()[:8])
	body, _ := json.Marshal(map[string]any{
		"name":     name,
		"cpuCount": 2,
		"memoryMB": 2048,
	})
	req := withAdmin(httptest.NewRequest(http.MethodPost, "/v1/templates", bytes.NewReader(body)))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out createTemplateV3Resp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.TemplateID == "" || out.BuildID == "" {
		t.Fatalf("missing ids: %+v", out)
	}
}

func TestHandler_getTemplateBuildStatus_notFound(t *testing.T) {
	tplSvc, cleanup := testTemplateService(t)
	defer cleanup()

	mux := http.NewServeMux()
	(&Handler{Templates: tplSvc}).Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/v1/templates/"+uuid.NewString()+"/builds/"+uuid.NewString()+"/status", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandler_startTemplateBuildV2_requiresBuilder(t *testing.T) {
	tplSvc, cleanup := testTemplateService(t)
	defer cleanup()

	ctx := context.Background()
	created, err := tplSvc.CreateTemplate(ctx, template.CreateTemplateRequest{
		Name: fmt.Sprintf("nobuild-http-%s", uuid.NewString()[:8]),
	})
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	(&Handler{Templates: tplSvc}).Mount(mux)

	body, _ := json.Marshal(map[string]any{"fromImage": "alpine:3.20"})
	path := "/v1/templates/" + created.TemplateID + "/builds/" + created.BuildID
	req := withAdmin(httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandler_templateCRUD(t *testing.T) {
	tplSvc, cleanup := testTemplateService(t)
	defer cleanup()

	mux := http.NewServeMux()
	(&Handler{Templates: tplSvc}).Mount(mux)

	ctx := context.Background()
	created, err := tplSvc.CreateTemplate(ctx, template.CreateTemplateRequest{
		Name:     fmt.Sprintf("crud-http-%s", uuid.NewString()[:8]),
		CPUCount: 1, MemoryMB: 512, Public: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/templates/"+created.TemplateID, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", rec.Code, rec.Body.String())
	}

	body, _ := json.Marshal(map[string]any{"description": "hello", "cpuCount": 2})
	req = withAdmin(httptest.NewRequest(http.MethodPatch, "/v1/templates/"+created.TemplateID, bytes.NewReader(body)))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH status=%d body=%s", rec.Code, rec.Body.String())
	}

	req = withAdmin(httptest.NewRequest(http.MethodDelete, "/v1/templates/"+created.TemplateID, nil))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandler_deleteBuiltinForbidden(t *testing.T) {
	tplSvc, cleanup := testTemplateService(t)
	defer cleanup()

	list, err := tplSvc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var baseID string
	for _, rec := range list {
		if rec.Name == "base" {
			baseID = rec.TemplateID
			break
		}
	}
	if baseID == "" {
		t.Fatal("base template missing")
	}

	mux := http.NewServeMux()
	(&Handler{Templates: tplSvc}).Mount(mux)

	req := withAdmin(httptest.NewRequest(http.MethodDelete, "/v1/templates/"+baseID, nil))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestRetiredTemplateRequestsRejected(t *testing.T) {
	mux := http.NewServeMux()
	(&Handler{Templates: template.NewService(template.NewStore(nil), "alpine:3.20")}).Mount(mux)
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/v1/templates", `{"name":"custom","slot":"browser"}`},
		{"POST", "/v1/templates", `{"name":"custom","profile":"mobile"}`},
		{"PATCH", "/v1/templates/test", `{"slot":"mobile"}`},
		{"POST", "/v1/templates/build", `{"name":"custom","slot":"browser"}`},
		{"POST", "/v1/templates/build", `{"name":"custom","spec":{"fromImage":"old/disk.qcow2"}}`},
		{"POST", "/v1/sandboxes", `{"slot":"browser"}`},
		{"POST", "/v1/sandboxes", `{"engine":"obsolete"}`},
	} {
		req := withAdmin(httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s %s: status=%d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}
