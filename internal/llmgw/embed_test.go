package llmgw

import (
	"net/http/httptest"
	"testing"
)

func TestEmbeddingAliasMapsToDefaultModel(t *testing.T) {
	m, err := NewModelMatcher(map[string]string{
		EmbeddingModelAlias: DefaultEmbeddingModel,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := m.Map(EmbeddingModelAlias)
	if !ok || got != DefaultEmbeddingModel {
		t.Fatalf("Map()=%q,%v want %s,true", got, ok, DefaultEmbeddingModel)
	}
	if EmbeddingDimensions != 1024 {
		t.Fatalf("EmbeddingDimensions=%d want 1024", EmbeddingDimensions)
	}
	if InternalVirtualKey == "" || EmbeddingModelAlias == "" {
		t.Fatal("internal key/alias empty")
	}
}

func TestInternalCredentialIsLocalAndNeverLogged(t *testing.T) {
	gw := &Gateway{}
	req := httptest.NewRequest("POST", "http://localhost/llmgw/openai/", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	for _, retired := range []string{legacyInternalKey, hashVirtualKey(legacyInternalKey)} {
		req.Header.Set("Authorization", "Bearer "+retired)
		if _, msg := gw.authenticate(req); msg == "" {
			t.Fatal("legacy internal credential accepted")
		}
	}
	req.Header.Set("Authorization", "Bearer "+InternalVirtualKey)
	if vk, msg := gw.authenticate(req); msg != "" || vk.Key != InternalVirtualName || vk.Name != InternalVirtualName {
		t.Fatal("expected a non-secret internal log identity")
	}
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	if _, msg := gw.authenticate(req); msg == "" {
		t.Fatal("internal credential accepted from a remote caller")
	}
}
