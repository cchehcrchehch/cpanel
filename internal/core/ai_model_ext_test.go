package core

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAIManualModelCreate(t *testing.T) {
	c, password, _, _ := newAITestCore(t)
	srv := httptest.NewServer(c.Handler())
	defer srv.Close()
	client, csrf := loginTestSession(t, srv.URL, password)
	csrfHeader := map[string]string{"X-CSRF-Token": csrf}
	providerSrv := newFakeAIProvider(t)
	_, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/providers/create", map[string]any{
		"name": "Manual", "type": "openai_compatible", "baseUrl": providerSrv.URL, "apiKey": "test-secret-key-123", "local": true,
	}, csrfHeader)
	p := decodeAIProvider(t, res)
	status, res := doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/models/create", map[string]any{
		"providerId": p.ID, "id": "org/custom-model:latest", "name": "自定义模型", "contextWindow": 32000, "reasoning": true, "default": true,
	}, csrfHeader)
	if status != 200 || res.Code != 200 || !strings.Contains(string(res.Data), `"id":"org/custom-model:latest"`) {
		t.Fatalf("manual model create: %d %+v", status, res)
	}
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/models/create", map[string]any{
		"providerId": p.ID, "id": "org/custom-model:latest",
	}, csrfHeader)
	if res.Code == 200 {
		t.Fatal("duplicate model id must fail")
	}
	_, res = doJSON(t, client, "POST", srv.URL+"/api/v2/core/ai/models/create", map[string]any{
		"providerId": p.ID, "id": "bad model id",
	}, csrfHeader)
	if res.Code == 200 {
		t.Fatal("invalid model id must fail")
	}
	_, res = doJSON(t, client, "GET", srv.URL+"/api/v2/core/ai/models", nil, nil)
	if !strings.Contains(string(res.Data), "org/custom-model:latest") || !strings.Contains(string(res.Data), `"default":true`) {
		t.Fatalf("models list missing manual model: %s", res.Data)
	}
}
