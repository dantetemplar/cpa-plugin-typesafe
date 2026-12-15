package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func decodeEnvelopeForTest(t *testing.T, raw []byte) envelope {
	t.Helper()
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode envelope: %v (%s)", err, raw)
	}
	return env
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func decodeManagementResponse(t *testing.T, env envelope) managementResponse {
	t.Helper()
	if !env.OK {
		t.Fatalf("management envelope failed: %+v", env.Error)
	}
	raw, err := json.Marshal(env.Result)
	if err != nil {
		t.Fatal(err)
	}
	var resp managementResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestParseLifecycleConfigOnlyHostSettings(t *testing.T) {
	cfg, err := parseLifecycleConfig([]byte("enabled: true\npriority: 10\nbase-url: https://ignored.example\napi-key: ignored\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled || cfg.Priority != 10 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if _, err = parseLifecycleConfig([]byte("enabled: maybe\n")); err == nil {
		t.Fatal("expected invalid enabled error")
	}
	if _, err = parseLifecycleConfig([]byte("priority: nope\n")); err == nil {
		t.Fatal("expected invalid priority error")
	}
}

func TestRegistrationAndModelsExposeDecisionsSupport(t *testing.T) {
	reg := decodeEnvelopeForTest(t, handleMethod("plugin.register", []byte(`{"config_yaml":""}`)))
	if !reg.OK {
		t.Fatalf("registration failed: %+v", reg.Error)
	}
	raw, _ := json.Marshal(reg.Result)
	var registrationValue struct {
		SchemaVersion uint32 `json:"schema_version"`
		Metadata      struct {
			Name         string `json:"name"`
			ConfigFields []struct {
				Name string `json:"name"`
			} `json:"config_fields"`
		} `json:"metadata"`
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &registrationValue); err != nil {
		t.Fatal(err)
	}
	if registrationValue.SchemaVersion != schemaVersion || registrationValue.Metadata.Name != pluginName {
		t.Fatalf("unexpected registration: %+v", registrationValue)
	}
	if registrationValue.Capabilities["auth_provider"] != false || registrationValue.Capabilities["executor"] != true || registrationValue.Capabilities["model_provider"] != true {
		t.Fatalf("unexpected registration capabilities: %+v", registrationValue.Capabilities)
	}
	if len(registrationValue.Metadata.ConfigFields) != 0 {
		t.Fatalf("credential settings must live in auth files, got plugin config fields: %+v", registrationValue.Metadata.ConfigFields)
	}

	modelsEnv := decodeEnvelopeForTest(t, handleMethod("model.static", []byte(`{}`)))
	modelsRaw, _ := json.Marshal(modelsEnv.Result)
	var response struct {
		Provider string
		Models   []modelInfo
	}
	if err := json.Unmarshal(modelsRaw, &response); err != nil {
		t.Fatal(err)
	}
	if response.Provider != providerID || len(response.Models) != 2 {
		t.Fatalf("unexpected model response: %+v", response)
	}
	for _, model := range response.Models {
		if !model.SupportsDecisions {
			t.Fatalf("model %s lacks SupportsDecisions", model.ID)
		}
	}
	var values map[string]any
	if json.Unmarshal(modelsRaw, &values) != nil {
		t.Fatal("invalid models response")
	}
	models, _ := values["Models"].([]any)
	found := false
	for _, item := range models {
		if model, ok := item.(map[string]any); ok {
			if _, exists := model["supports_decisions"]; exists {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("model response does not expose supports_decisions: %s", modelsRaw)
	}
}

func translateAuthRequest(t *testing.T, provider, fileName string, record map[string]any) []byte {
	t.Helper()
	rawRecord, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return mustJSON(t, authParseRequest{Provider: provider, FileName: fileName, RawJSON: rawRecord})
}

func TestAuthParseUsesPerAuthFileSettings(t *testing.T) {
	t.Setenv("TS_KEY_A", "key-a")
	record := map[string]any{
		"type":            "typesafe",
		"id":              "work",
		"label":           "Work",
		"api_key":         "${TS_KEY_A}",
		"base_url":        "https://example.test/proxy",
		"console_cookie":  "Cookie: session=abc; theme=dark",
		"request_timeout": "2m",
		"disabled":        true,
	}
	parsedEnv := decodeEnvelopeForTest(t, handleMethod("auth.parse", translateAuthRequest(t, providerID, "work.json", record)))
	if !parsedEnv.OK {
		t.Fatalf("auth.parse failed: %+v", parsedEnv.Error)
	}
	raw, _ := json.Marshal(parsedEnv.Result)
	var parsed authParseResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if !parsed.Handled || parsed.Auth.Provider != providerID || parsed.Auth.ID != "work" || parsed.Auth.Label != "Work" || !parsed.Auth.Disabled {
		t.Fatalf("unexpected parsed auth: %+v", parsed)
	}
	if parsed.Auth.Attributes["api_key"] != "key-a" {
		t.Fatalf("unexpected attributes: %+v", parsed.Auth.Attributes)
	}
	if _, hasBaseURL := parsed.Auth.Attributes["base_url"]; hasBaseURL {
		t.Fatalf("base_url attribute would make CPA bind an OpenAI-compat executor: %+v", parsed.Auth.Attributes)
	}
	if _, leaked := parsed.Auth.Metadata["api_key"]; leaked {
		t.Fatalf("api_key leaked into metadata: %+v", parsed.Auth.Metadata)
	}
	if _, leaked := parsed.Auth.Metadata["console_cookie"]; leaked {
		t.Fatalf("console_cookie leaked into metadata: %+v", parsed.Auth.Metadata)
	}

	other := decodeEnvelopeForTest(t, handleMethod("auth.parse", translateAuthRequest(t, "codex", "codex.json", map[string]any{"type": "codex"})))
	rawOther, _ := json.Marshal(other.Result)
	var otherResult struct{ Handled bool }
	if err := json.Unmarshal(rawOther, &otherResult); err != nil || otherResult.Handled {
		t.Fatalf("other provider handled: %s", rawOther)
	}

	missingKey := decodeEnvelopeForTest(t, handleMethod("auth.parse", translateAuthRequest(t, providerID, "bad.json", map[string]any{"type": "typesafe", "label": "Bad"})))
	if missingKey.OK || missingKey.Error == nil || missingKey.Error.Code != "auth_failure" {
		t.Fatalf("expected missing api_key failure, got %+v", missingKey)
	}

	second := decodeEnvelopeForTest(t, handleMethod("auth.parse", translateAuthRequest(t, providerID, "second.json", map[string]any{"type": "typesafe", "api_key": "key-b"})))
	if !second.OK {
		t.Fatalf("second auth parse failed: %+v", second.Error)
	}
	rawSecond, _ := json.Marshal(second.Result)
	var secondAuth authParseResponse
	if err := json.Unmarshal(rawSecond, &secondAuth); err != nil {
		t.Fatal(err)
	}
	if secondAuth.Auth.ID == parsed.Auth.ID || secondAuth.Auth.ID == "" {
		t.Fatalf("expected distinct derived credential ID, got %q", secondAuth.Auth.ID)
	}

	refreshRecord, _ := json.Marshal(record)
	refresh := decodeEnvelopeForTest(t, handleMethod("auth.refresh", mustJSON(t, authRefreshRequest{
		AuthID: "work", AuthProvider: providerID, StorageJSON: refreshRecord,
	})))
	if !refresh.OK {
		t.Fatalf("auth.refresh failed: %+v", refresh.Error)
	}
}

func TestBuildTypeSafePayloadRestoresSystemOneShape(t *testing.T) {
	request := executorRequest{
		Model:   "jev-latest",
		Payload: []byte(`{"model":"jev-latest","state":{"text":"hi"},"input":{"text":"hi"},"questions":[{}],"typesafe_questions":{"urgent":{"type":"noul","instructions":"Is it urgent?"}},"extra":"keep"}`),
	}
	payload, err := buildTypeSafePayload(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := payload["typesafe_questions"]; exists {
		t.Fatal("wrapper field leaked upstream")
	}
	if _, exists := payload["input"]; exists {
		t.Fatal("synthetic input leaked upstream")
	}
	if payload["extra"] != "keep" {
		t.Fatal("extra field was dropped")
	}
	questions, ok := payload["questions"].(map[string]any)
	if !ok {
		t.Fatalf("questions was not restored to object: %#v", payload["questions"])
	}
	if _, ok := questions["urgent"]; !ok {
		t.Fatalf("question key missing: %#v", questions)
	}

	if _, err := buildTypeSafePayload(executorRequest{Model: "jev-latest", Payload: []byte(`{"model":"jev-latest","questions":[{"type":"predicate"}]}`)}); err == nil {
		t.Fatal("expected rejection for a request without TypeSafe wrapper")
	}
}

func TestUpstreamErrorParsingAndRetryAfter(t *testing.T) {
	if got := extractMessage([]byte(`{"error":{"message":"limited"}}`)); got != "limited" {
		t.Fatalf("extractMessage = %q", got)
	}
	if got := extractMessage([]byte(`{"error":"plain"}`)); got != "plain" {
		t.Fatalf("extractMessage = %q", got)
	}
	header := http.Header{}
	header.Set("Retry-After", "7")
	if got := parseRetryAfter(header); got != 7 {
		t.Fatalf("parseRetryAfter = %d", got)
	}
	header.Set("Retry-After", "not-a-date")
	if got := parseRetryAfter(header); got != 0 {
		t.Fatalf("parseRetryAfter invalid = %d", got)
	}
}

func TestDefaultStateFilesLiveOutsideAuthDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("TYPESAFE_STATE_DIR", "")
	t.Setenv("TYPESAFE_USAGE_FILE", "")
	t.Setenv("TYPESAFE_CONSOLE_COOKIE_FILE", "")

	wantUsage := filepath.Join(home, ".local", "state", "cpa-typesafe", "typesafe-usage.json")
	wantCookie := filepath.Join(home, ".local", "state", "cpa-typesafe", "typesafe-console-cookie.json")
	if got := resolveUsageFile(); got != wantUsage {
		t.Fatalf("resolveUsageFile() = %q, want %q", got, wantUsage)
	}
	if got := consoleCookieCachePath(); got != wantCookie {
		t.Fatalf("consoleCookieCachePath() = %q, want %q", got, wantCookie)
	}
	if strings.Contains(wantUsage, ".cli-proxy-api") || strings.Contains(wantCookie, ".cli-proxy-api") {
		t.Fatalf("state files must not live in the auth dir: %q %q", wantUsage, wantCookie)
	}
}

func TestExecuteUsesPerAuthSettingsAndTracksUsagePerAuth(t *testing.T) {
	usageFile := t.TempDir() + "/typesafe-usage.json"
	t.Setenv("TYPESAFE_USAGE_FILE", usageFile)

	var authHeaders []string
	var requestedPaths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		requestedPaths = append(requestedPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"jev-latest","answers":{"q":{"type":"noul","noul":0.9}},"usage":{"input_tokens":120,"output_tokens":15}}`))
	}))
	defer upstream.Close()

	makeRecord := func(key, base string) []byte {
		return mustJSON(t, map[string]any{
			"type": "typesafe", "id": key, "label": key, "api_key": key, "base_url": upstream.URL + base,
		})
	}
	execute := func(authID string, storage []byte) {
		t.Helper()
		env := decodeEnvelopeForTest(t, handleMethod("executor.execute", mustJSON(t, executorRequest{
			AuthID:       authID,
			AuthProvider: providerID,
			Model:        "jev-latest",
			StorageJSON:  storage,
			Payload:      []byte(`{"model":"jev-latest","state":"Hi!","questions":[{}],"typesafe_questions":{"q":{"type":"noul","instructions":"Is it hi?"}}}`),
		})))
		if !env.OK {
			t.Fatalf("executor.execute failed for %s: %+v", authID, env.Error)
		}
	}
	execute("cred-a", makeRecord("key-a", ""))
	execute("cred-a", makeRecord("key-a", ""))
	execute("cred-b", makeRecord("key-b", ""))
	if len(authHeaders) != 3 || authHeaders[0] != "Bearer key-a" || authHeaders[2] != "Bearer key-b" {
		t.Fatalf("unexpected upstream auth headers: %+v", authHeaders)
	}

	store := readUsageStore(usageFile)
	if store.Credentials["cred-a"].InputTokens != 240 || store.Credentials["cred-a"].Requests != 2 {
		t.Fatalf("unexpected cred-a stats: %+v", store.Credentials["cred-a"])
	}
	if store.Credentials["cred-b"].InputTokens != 120 || store.Credentials["cred-b"].Requests != 1 {
		t.Fatalf("unexpected cred-b stats: %+v", store.Credentials["cred-b"])
	}

	noKey := decodeEnvelopeForTest(t, handleMethod("executor.execute", mustJSON(t, executorRequest{
		Model: "jev-latest", Payload: []byte(`{"model":"jev-latest","state":"Hi!","questions":[{}],"typesafe_questions":{"q":{"type":"noul"}}}`),
	})))
	if noKey.OK || noKey.Error == nil || noKey.Error.HTTPStatus != 401 {
		t.Fatalf("expected 401 without auth api_key, got %+v", noKey)
	}
}

func TestQuotaFetchReportsTrackedUsagePerAuth(t *testing.T) {
	usageFile := t.TempDir() + "/typesafe-usage.json"
	t.Setenv("TYPESAFE_USAGE_FILE", usageFile)
	recordUsage("cred-a", true, 1000, 200)
	recordUsage("cred-a", true, 500, 50)
	recordUsage("cred-a", false, 0, 0)
	recordUsage("cred-b", true, 70, 5)

	describe := decodeEnvelopeForTest(t, handleMethod("quota.describe", []byte(`{}`)))
	if !describe.OK {
		t.Fatalf("quota.describe failed: %+v", describe.Error)
	}
	storage := mustJSON(t, map[string]any{"type": "typesafe", "id": "cred-a", "api_key": "test-key"})
	fetch := decodeEnvelopeForTest(t, handleMethod("quota.fetch", mustJSON(t, quotaFetchRequest{
		AuthID: "cred-a", Provider: providerID, StorageJSON: storage,
	})))
	if !fetch.OK {
		t.Fatalf("quota.fetch failed: %+v", fetch.Error)
	}
	raw, _ := json.Marshal(fetch.Result)
	var quota quotaFetchResponse
	if err := json.Unmarshal(raw, &quota); err != nil {
		t.Fatal(err)
	}
	metrics := map[string]float64{}
	for _, metric := range quota.Summary {
		metrics[metric.Key] = metric.Value
	}
	if quota.Subscription == nil || quota.Subscription.TierName != "TypeSafe Jev" {
		t.Fatalf("unexpected subscription: %+v", quota.Subscription)
	}
	if metrics["input_tokens"] != 1500 || metrics["output_tokens"] != 250 || metrics["requests"] != 3 {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}
	expectedCost := 1500 * 0.042 / 1_000_000
	if diff := metrics["estimated_spend"] - expectedCost; diff < -1e-12 || diff > 1e-12 {
		t.Fatalf("estimated_spend = %v, want %v", metrics["estimated_spend"], expectedCost)
	}

	fetchB := decodeEnvelopeForTest(t, handleMethod("quota.fetch", mustJSON(t, quotaFetchRequest{
		AuthID: "cred-b", Provider: providerID,
		StorageJSON: mustJSON(t, map[string]any{"type": "typesafe", "id": "cred-b", "api_key": "other"}),
	})))
	rawB, _ := json.Marshal(fetchB.Result)
	var quotaB quotaFetchResponse
	if err := json.Unmarshal(rawB, &quotaB); err != nil {
		t.Fatal(err)
	}
	for _, metric := range quotaB.Summary {
		if metric.Key == "input_tokens" && metric.Value != 70 {
			t.Fatalf("cred-b input_tokens = %v, want 70", metric.Value)
		}
	}

	if usage, _ := extractUsage([]byte(`{"usage":{"input_tokens":12,"output_tokens":3}}`)); usage != 12 {
		t.Fatalf("extractUsage failed: %d", usage)
	}
}

func TestConsoleCookieQuotaBalanceAndCookieRotationPerAuth(t *testing.T) {
	usageFile := t.TempDir() + "/typesafe-usage.json"
	t.Setenv("TYPESAFE_USAGE_FILE", usageFile)
	recordUsage("cred-a", true, 1000, 50)

	var cookies []string
	var modes []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "https://console.typesafe.ai" || r.Header.Get("Referer") != "https://console.typesafe.ai/billing" {
			t.Errorf("missing same-origin headers: %v", r.Header)
		}
		cookies = append(cookies, r.Header.Get("Cookie"))
		mode := "ok"
		if len(modes) > 0 {
			mode = modes[0]
		}
		if mode == "expired" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"Unauthorized","code":"session_expired"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Add("Set-Cookie", "session=new; Path=/; HttpOnly; Max-Age=3600")
		w.Header().Add("Set-Cookie", "__cf_bm=cloudflare; Path=/")
		_, _ = w.Write([]byte(`{"billing":{"plan":"free_plan","spent":0.01,"balance":4.98,"cycleLabel":"September 2026","credits":[{"id":"c1","amount":5,"remaining":4.98,"expiresAt":"2026-10-19T00:00:00Z"},{"id":"c2","amount":2,"remaining":0,"expiresAt":"2026-10-19T00:00:00Z"}]}}`))
	}))
	defer upstream.Close()
	oldURL := consoleBillingURL
	consoleBillingURL = upstream.URL
	defer func() { consoleBillingURL = oldURL }()

	storage := mustJSON(t, map[string]any{
		"type": "typesafe", "id": "cred-a", "api_key": "test-key", "console_cookie": "session=old; theme=dark",
	})
	fetch := func(storageJSON []byte) envelope {
		return decodeEnvelopeForTest(t, handleMethod("quota.fetch", mustJSON(t, quotaFetchRequest{
			AuthID: "cred-a", Provider: providerID, StorageJSON: storageJSON,
		})))
	}
	first := fetch(storage)
	if !first.OK {
		t.Fatalf("quota fetch failed: %+v", first.Error)
	}
	raw, _ := json.Marshal(first.Result)
	var quota quotaFetchResponse
	if err := json.Unmarshal(raw, &quota); err != nil {
		t.Fatal(err)
	}
	metrics := map[string]float64{}
	for _, metric := range quota.Summary {
		metrics[metric.Key] = metric.Value
	}
	if metrics["balance"] != 4.98 || metrics["spent"] != 0.01 || metrics["input_tokens"] != 1000 {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}
	if quota.Subscription == nil || quota.Subscription.Plan != "Free" {
		t.Fatalf("unexpected subscription: %+v", quota.Subscription)
	}
	if len(quota.Groups) != 1 || len(quota.Groups[0].Buckets) != 1 {
		t.Fatalf("unexpected credit groups: %+v", quota.Groups)
	}
	bucket := quota.Groups[0].Buckets[0]
	if bucket.ResetTime != "2026-10-19T00:00:00Z" || bucket.RemainingFraction < 0.99 || bucket.RemainingFraction > 1.0 {
		t.Fatalf("unexpected credit bucket: %+v", bucket)
	}

	second := fetch(storage)
	if !second.OK {
		t.Fatalf("second quota fetch failed: %+v", second.Error)
	}
	if len(cookies) != 2 {
		t.Fatalf("cookie requests = %d, want 2", len(cookies))
	}
	if cookies[0] != "session=old; theme=dark" {
		t.Fatalf("first cookie = %q", cookies[0])
	}
	if cookies[1] != "session=new; theme=dark; __cf_bm=cloudflare" {
		t.Fatalf("rotated cookie = %q", cookies[1])
	}

	// Another credential has its own cookie cache entry and does not reuse cred-a's rotated cookie.
	otherStorage := mustJSON(t, map[string]any{
		"type": "typesafe", "id": "cred-b", "api_key": "other-key", "console_cookie": "session=other",
	})
	other := decodeEnvelopeForTest(t, handleMethod("quota.fetch", mustJSON(t, quotaFetchRequest{
		AuthID: "cred-b", Provider: providerID, StorageJSON: otherStorage,
	})))
	if !other.OK {
		t.Fatalf("other quota fetch failed: %+v", other.Error)
	}
	if cookies[len(cookies)-1] != "session=other" {
		t.Fatalf("other credential cookie = %q, want session=other", cookies[len(cookies)-1])
	}

	modes = []string{"expired"}
	expired := fetch(storage)
	if expired.OK || expired.Error == nil || expired.Error.HTTPStatus != 401 || !containsString([]byte(expired.Error.Message), "session expired") {
		t.Fatalf("unexpected expired envelope: %+v", expired)
	}
}

func TestAuthFileCredentialSettingsValidation(t *testing.T) {
	t.Setenv("TS_COOKIE_TEST", "session=abc")
	settings, record, err := credentialSettingsFromRaw([]byte(`{"type":"typesafe","api_key":"key","console_cookie":"Cookie: ${TS_COOKIE_TEST}; other=1","request_timeout":"2m","label":"Work"}`))
	if err != nil {
		t.Fatal(err)
	}
	if settings.APIKey != "key" || settings.BaseURL != defaultBaseURL || settings.Timeout != 2*time.Minute || settings.ConsoleCookie != "session=abc; other=1" {
		t.Fatalf("unexpected settings: %+v", settings)
	}
	if record["label"] != "Work" {
		t.Fatalf("unexpected record: %+v", record)
	}
	if _, _, err := credentialSettingsFromRaw([]byte(`{"type":"typesafe"}`)); err == nil {
		t.Fatal("expected missing api_key error")
	}
	if _, _, err := credentialSettingsFromRaw([]byte(`{"type":"typesafe","api_key":"key","request_timeout":"nope"}`)); err == nil {
		t.Fatal("expected invalid request_timeout error")
	}
	if _, _, err := credentialSettingsFromRaw([]byte(`{"type":"typesafe","api_key":"key","base_url":"ftp://example.test"}`)); err == nil {
		t.Fatal("expected invalid base_url error")
	}
}

func TestManagementRoutesAndPage(t *testing.T) {
	state.mu.Lock()
	previous := state.cfg
	state.cfg = pluginConfig{Enabled: true, Priority: 12}
	state.mu.Unlock()
	defer func() {
		state.mu.Lock()
		state.cfg = previous
		state.mu.Unlock()
	}()

	reg := decodeEnvelopeForTest(t, handleMethod("management.register", []byte(`{}`)))
	if !reg.OK {
		t.Fatalf("management.register failed: %+v", reg.Error)
	}
	rawReg, _ := json.Marshal(reg.Result)
	var managed struct {
		Routes []struct {
			Method string
			Path   string
		}
		Resources []struct {
			Path        string
			Menu        string
			Description string
		}
	}
	if err := json.Unmarshal(rawReg, &managed); err != nil {
		t.Fatal(err)
	}
	if len(managed.Resources) != 1 || managed.Resources[0].Menu != "TypeSafe" || managed.Resources[0].Path != "/status" {
		t.Fatalf("unexpected resources: %s", rawReg)
	}
	if len(managed.Routes) != 2 {
		t.Fatalf("unexpected routes: %s", rawReg)
	}

	pageResp := decodeManagementResponse(t, decodeEnvelopeForTest(t, handleMethod("management.handle", mustJSON(t, managementRequest{
		Method: "GET", Path: "/v0/resource/plugins/cpa-typesafe/status",
	}))))
	if pageResp.StatusCode != 200 || len(pageResp.Body) == 0 || !containsString(pageResp.Body, "TypeSafe") || !containsString(pageResp.Body, "/v1/systemone") {
		t.Fatalf("unexpected page response: status=%d body=%q", pageResp.StatusCode, string(pageResp.Body[:min(len(pageResp.Body), 200)]))
	}

	statusResp := decodeManagementResponse(t, decodeEnvelopeForTest(t, handleMethod("management.handle", mustJSON(t, managementRequest{
		Method: "GET", Path: "/v0/management/plugins/cpa-typesafe/status",
	}))))
	var status pluginStatusResponse
	if err := json.Unmarshal(statusResp.Body, &status); err != nil {
		t.Fatal(err)
	}
	if status.Provider != providerID || !status.Enabled || status.Priority != 12 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if len(status.Models) != 2 || status.Models[0].Name != "jev-latest" {
		t.Fatalf("unexpected models: %+v", status.Models)
	}

	missingReq := decodeEnvelopeForTest(t, handleMethod("management.handle", mustJSON(t, managementRequest{
		Method: "GET", Path: "/v0/management/plugins/cpa-typesafe/nope",
	})))
	missingResp := decodeManagementResponse(t, missingReq)
	if missingResp.StatusCode != 404 {
		t.Fatalf("unknown route status = %d, want 404", missingResp.StatusCode)
	}
}

func TestLoginStartOpensTypeSafePageAndPollGuidesToAuthFile(t *testing.T) {
	startEnv := decodeEnvelopeForTest(t, handleMethod("auth.login.start", mustJSON(t, authLoginStartRequest{
		Provider: providerID, BaseURL: "https://cpa.example.test/v8/management/oauth/callback",
	})))
	if !startEnv.OK {
		t.Fatalf("auth.login.start failed: %+v", startEnv.Error)
	}
	rawStart, _ := json.Marshal(startEnv.Result)
	var start loginStartResponse
	if err := json.Unmarshal(rawStart, &start); err != nil {
		t.Fatal(err)
	}
	if start.State == "" || start.URL == "" || !containsString([]byte(start.URL), "/v0/resource/plugins/cpa-typesafe/status?connect=1") {
		t.Fatalf("unexpected start response: %+v", start)
	}

	poll := decodeEnvelopeForTest(t, handleMethod("auth.login.poll", mustJSON(t, authLoginPollRequest{Provider: providerID, State: start.State})))
	rawPoll, _ := json.Marshal(poll.Result)
	var pollResp loginPollResponse
	if err := json.Unmarshal(rawPoll, &pollResp); err != nil || pollResp.Status != "error" || !containsString([]byte(pollResp.Message), "per auth file") {
		t.Fatalf("unexpected poll: %s", rawPoll)
	}
}

func TestConnectionTestAgainstModelsEndpoint(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad auth"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"name":"jev-latest","description":"Jev"}]}`))
	}))
	defer upstream.Close()

	resp := decodeManagementResponse(t, decodeEnvelopeForTest(t, handleMethod("management.handle", mustJSON(t, managementRequest{
		Method: "POST", Path: "/v0/management/plugins/cpa-typesafe/test",
		Body: mustJSON(t, connectionTestRequest{APIKey: "test-key", BaseURL: upstream.URL}),
	}))))
	var result connectionTestResponse
	if err := json.Unmarshal(resp.Body, &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Status != 200 || len(result.Models) != 1 || result.Models[0].Name != "jev-latest" {
		t.Fatalf("unexpected test result: %+v", result)
	}

	override := decodeManagementResponse(t, decodeEnvelopeForTest(t, handleMethod("management.handle", mustJSON(t, managementRequest{
		Method: "POST", Path: "/v0/management/plugins/cpa-typesafe/test",
		Body: mustJSON(t, connectionTestRequest{APIKey: "wrong", BaseURL: upstream.URL}),
	}))))
	var failed connectionTestResponse
	if err := json.Unmarshal(override.Body, &failed); err != nil {
		t.Fatal(err)
	}
	if failed.OK || failed.Status != 401 || failed.Error != "bad auth" {
		t.Fatalf("unexpected failed test result: %+v", failed)
	}
}

func containsString(data []byte, needle string) bool {
	return len(data) > 0 && len(needle) > 0 && stringContains(string(data), needle)
}

func stringContains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

var _ = os.Getenv
