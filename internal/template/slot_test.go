package template

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestAgentOnlyTemplates(t *testing.T) {
	ctx := context.Background()
	store := NewStore(nil)
	svc := NewService(store, "alpine:3.20")
	for _, slot := range []string{" browser ", "MOBILE"} {
		for _, req := range []CreateTemplateRequest{
			{Name: "custom", Slot: slot},
			{Name: "custom", Slot: "agent", Profile: slot},
		} {
			if _, err := svc.CreateTemplate(ctx, req); !errors.Is(err, ErrUnsupportedTemplate) {
				t.Fatalf("create %+v: %v", req, err)
			}
		}
		for _, req := range []UpdateTemplateRequest{{Slot: &slot}, {Profile: &slot}} {
			if _, err := svc.Update(ctx, "id", req); !errors.Is(err, ErrUnsupportedTemplate) {
				t.Fatalf("update %+v: %v", req, err)
			}
		}
	}
	for _, ref := range []string{"browser-desktop", "default/BROWSER-DESKTOP:v1", "old/disk.qcow2"} {
		if _, err := svc.Resolve(ctx, ref); !errors.Is(err, ErrUnsupportedTemplate) {
			t.Fatalf("resolve %s: %v", ref, err)
		}
		for _, spec := range []BuildSpec{{FromImage: ref}, {FromTemplate: ref}} {
			if _, err := svc.StartBuild(ctx, "id", "build", spec, CreateBuildRequest{}); !errors.Is(err, ErrUnsupportedTemplate) {
				t.Fatalf("build %+v: %v", spec, err)
			}
		}
	}
	entries := builtinEntries("docker", "")
	if len(entries) != 4 || len(BuiltinNames) != len(entries) {
		t.Fatalf("unexpected builtins: %+v", entries)
	}
	for _, e := range entries {
		if e.Slot != "agent" || !IsBuiltin(e.Namespace, e.Name, "system") {
			t.Fatalf("unexpected builtin: %+v", e)
		}
	}
}

func TestStoredBrowserTemplateIsPreservedAndNeverResolvedAsImage(t *testing.T) {
	store, db := testStore(t)
	ctx := context.Background()
	svc := NewService(store, "alpine:3.20")
	name := "legacy-" + uuid.NewString()[:8]
	created, err := store.CreateTemplate(ctx, CreateTemplateRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { deleteTemplateByName(t, db, DefaultNamespace, name) })
	if _, err := db.ExecContext(ctx, "UPDATE templates SET slot='browser' WHERE id=$1", created.TemplateID); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{name, name + ":missing", created.BuildID} {
		if _, err := svc.Resolve(ctx, ref); !errors.Is(err, ErrUnsupportedTemplate) {
			t.Fatalf("waiting template %q: %v", ref, err)
		}
	}
	if _, err := db.ExecContext(ctx, "UPDATE template_builds SET status='ready', artifact_ref='old/disk.qcow2' WHERE id=$1", created.BuildID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Seed(ctx, "docker"); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{name, created.BuildID} {
		if _, err := svc.Resolve(ctx, ref); !errors.Is(err, ErrUnsupportedTemplate) {
			t.Fatalf("legacy template %q: %v", ref, err)
		}
	}
	if _, err := svc.Get(ctx, created.TemplateID); !errors.Is(err, ErrUnsupportedTemplate) {
		t.Fatalf("get legacy template: %v", err)
	}
	if err := svc.Delete(ctx, created.TemplateID); !errors.Is(err, ErrUnsupportedTemplate) {
		t.Fatalf("delete legacy template: %v", err)
	}
	list, err := svc.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range list {
		if rec.TemplateID == created.TemplateID {
			t.Fatalf("retired template still listed: %+v", rec)
		}
	}
	var slot, artifact string
	err = db.QueryRowContext(ctx, "SELECT t.slot, b.artifact_ref FROM templates t JOIN template_builds b ON b.template_id=t.id WHERE b.id=$1", created.BuildID).Scan(&slot, &artifact)
	if err != nil || slot != "browser" || artifact != "old/disk.qcow2" {
		t.Fatalf("stored data changed: %q %q %v", slot, artifact, err)
	}
}
