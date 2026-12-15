package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct {
	void* ptr;
	size_t len;
} cliproxy_buffer;

typedef int (*cliproxy_host_call_fn)(void*, const char*, const uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_host_free_fn)(void*, size_t);

typedef struct {
	uint32_t abi_version;
	void* host_ctx;
	cliproxy_host_call_fn call;
	cliproxy_host_free_fn free_buffer;
} cliproxy_host_api;

typedef int (*cliproxy_plugin_call_fn)(char*, uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_plugin_free_fn)(void*, size_t);
typedef void (*cliproxy_plugin_shutdown_fn)(void);

typedef struct {
	uint32_t abi_version;
	cliproxy_plugin_call_fn call;
	cliproxy_plugin_free_fn free_buffer;
	cliproxy_plugin_shutdown_fn shutdown;
} cliproxy_plugin_api;

extern int cliproxyPluginCall(char*, uint8_t*, size_t, cliproxy_buffer*);
extern void cliproxyPluginFree(void*, size_t);
extern void cliproxyPluginShutdown(void);

static const cliproxy_host_api* stored_host;

static void store_host_api(const cliproxy_host_api* host) {
	stored_host = host;
}

static int call_host_api(const char* method, const uint8_t* request, size_t request_len, cliproxy_buffer* response) {
	if (stored_host == NULL || stored_host->call == NULL) {
		return 1;
	}
	return stored_host->call(stored_host->host_ctx, method, request, request_len, response);
}

static void free_host_buffer(void* ptr, size_t len) {
	if (stored_host != NULL && stored_host->free_buffer != NULL && ptr != NULL) {
		stored_host->free_buffer(ptr, len);
	}
}
*/
import "C"

import (
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

//go:embed ui.html
var managementUI []byte

const (
	abiVersion           uint32 = 1
	schemaVersion        uint32 = 13
	providerID                  = "typesafe"
	pluginName                  = "TypeSafe"
	pluginVersion               = "0.5.0"
	author                      = "dantetemplar"
	repository                  = "https://github.com/dantetemplar/cpa-plugin-typesafe"
	authFileName                = "typesafe.json"
	authID                      = "typesafe"
	defaultBaseURL              = "https://api.typesafe.ai"
	defaultTimeout              = 5 * time.Minute
	maxErrorBody                = 800
	managementPathPrefix        = "/v0/management/plugins/cpa-typesafe"
	resourcePathSuffix          = "/v0/resource/plugins/cpa-typesafe"
	consoleUserAgent            = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36"
)

var consoleBillingURL = "https://console.typesafe.ai/api/billing/overview"

type envelope struct {
	OK     bool           `json:"ok"`
	Result any            `json:"result,omitempty"`
	Error  *envelopeError `json:"error,omitempty"`
}

type envelopeError struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	HTTPStatus        int    `json:"http_status,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

func okEnvelope(result any) []byte {
	raw, errMarshal := json.Marshal(envelope{OK: true, Result: result})
	if errMarshal != nil {
		return errorEnvelope("plugin_error", "failed to encode response", 0, 0)
	}
	return raw
}

func errorEnvelope(code, message string, status, retryAfter int) []byte {
	raw, _ := json.Marshal(envelope{OK: false, Error: &envelopeError{
		Code: code, Message: message, HTTPStatus: status, RetryAfterSeconds: retryAfter,
	}})
	return raw
}

type configField struct {
	Name        string
	Type        string
	Default     any
	EnumValues  []string
	Description string
}

type metadata struct {
	Name             string
	Version          string
	Author           string
	GitHubRepository string
	Logo             string
	ConfigFields     []configField
}

type capabilities struct {
	ModelProvider         bool     `json:"model_provider"`
	AuthProvider          bool     `json:"auth_provider"`
	Executor              bool     `json:"executor"`
	ExecutorModelScope    string   `json:"executor_model_scope"`
	ExecutorInputFormats  []string `json:"executor_input_formats,omitempty"`
	ExecutorOutputFormats []string `json:"executor_output_formats,omitempty"`
	ManagementAPI         bool     `json:"management_api,omitempty"`
	QuotaProvider         bool     `json:"quota_provider,omitempty"`
}

type registration struct {
	SchemaVersion uint32       `json:"schema_version"`
	Metadata      metadata     `json:"metadata"`
	Capabilities  capabilities `json:"capabilities"`
}

func registrationEnvelope() []byte {
	return okEnvelope(registration{
		SchemaVersion: schemaVersion,
		Metadata: metadata{
			Name:             pluginName,
			Version:          pluginVersion,
			Author:           author,
			GitHubRepository: repository,
			Logo:             "data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCA2NCA2NCI+PHJlY3Qgd2lkdGg9IjY0IiBoZWlnaHQ9IjY0IiByeD0iMTQiIGZpbGw9IiMwZjc2NmUiLz48dGV4dCB4PSIzMiIgeT0iNDEiIGZvbnQtZmFtaWx5PSJBcmlhbCxzYW5zLXNlcmlmIiBmb250LXNpemU9IjI4IiBmb250LXdlaWdodD0iNzAwIiB0ZXh0LWFuY2hvcj0ibWlkZGxlIiBmaWxsPSIjZmZmZmZmIj5UUzwvdGV4dD48L3N2Zz4=",
			ConfigFields:     []configField{},
		},
		Capabilities: capabilities{
			ModelProvider:         true,
			AuthProvider:          false,
			Executor:              true,
			ExecutorModelScope:    "oauth",
			ExecutorInputFormats:  []string{"openai-decisions"},
			ExecutorOutputFormats: []string{"openai-decisions"},
			ManagementAPI:         true,
			QuotaProvider:         true,
		},
	})
}

type modelInfo struct {
	ID                         string
	Object                     string
	Created                    int64
	OwnedBy                    string
	Type                       string
	DisplayName                string
	Name                       string
	Version                    string
	Description                string
	SupportedGenerationMethods []string
	SupportedInputModalities   []string
	SupportedOutputModalities  []string
	SupportsDecisions          bool `json:"supports_decisions,omitempty"`
	UserDefined                bool
}

func typesafeModels() []modelInfo {
	return []modelInfo{
		{
			ID:                         "jev-latest",
			Object:                     "model",
			OwnedBy:                    providerID,
			Type:                       "model",
			DisplayName:                "Jev Latest",
			Name:                       "jev-latest",
			Description:                "The latest iteration of TypeSafe's System One Model: Jev",
			SupportedGenerationMethods: []string{"decisions"},
			SupportedInputModalities:   []string{"text", "image"},
			SupportedOutputModalities:  []string{"text"},
			SupportsDecisions:          true,
			UserDefined:                true,
		},
		{
			ID:                         "jev-preview",
			Object:                     "model",
			OwnedBy:                    providerID,
			Type:                       "model",
			DisplayName:                "Jev Preview",
			Name:                       "jev-preview",
			Description:                "Preview the next version of Jev before it gets promoted to jev-latest",
			SupportedGenerationMethods: []string{"decisions"},
			SupportedInputModalities:   []string{"text", "image"},
			SupportedOutputModalities:  []string{"text"},
			SupportsDecisions:          true,
			UserDefined:                true,
		},
	}
}

type modelResponse struct {
	Provider string
	Models   []modelInfo
}

type credentialSettings struct {
	APIKey        string
	BaseURL       string
	Timeout       time.Duration
	ConsoleCookie string
}

type pluginConfig struct {
	Enabled  bool
	Priority int
}

var state struct {
	mu  sync.RWMutex
	cfg pluginConfig
}

func currentConfig() pluginConfig {
	state.mu.RLock()
	defer state.mu.RUnlock()
	return state.cfg
}

func parseLifecycleConfig(raw []byte) (pluginConfig, error) {
	cfg := pluginConfig{Enabled: true}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		index := strings.Index(line, ":")
		if index < 0 {
			continue
		}
		key := strings.TrimSpace(stripYAMLQuotes(strings.TrimSpace(line[:index])))
		value := stripYAMLQuotes(strings.TrimSpace(stripYAMLComment(strings.TrimSpace(line[index+1:]))))
		switch key {
		case "enabled":
			if value != "" {
				parsed, errBool := strconv.ParseBool(strings.ToLower(value))
				if errBool != nil {
					return pluginConfig{}, fmt.Errorf("enabled must be a boolean")
				}
				cfg.Enabled = parsed
			}
		case "priority":
			if value != "" {
				parsed, errInt := strconv.Atoi(value)
				if errInt != nil {
					return pluginConfig{}, fmt.Errorf("priority must be an integer")
				}
				cfg.Priority = parsed
			}
		}
	}
	return cfg, nil
}

func firstStringField(record map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := record[key].(string); ok {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func credentialSettingsFromRecord(record map[string]any) (credentialSettings, error) {
	settings := credentialSettings{BaseURL: defaultBaseURL, Timeout: defaultTimeout}
	settings.APIKey = strings.TrimSpace(os.ExpandEnv(firstStringField(record, "api_key", "apiKey", "api-key", "key")))
	if settings.APIKey == "" {
		return credentialSettings{}, fmt.Errorf("api_key is required in the TypeSafe auth file")
	}
	if strings.ContainsAny(settings.APIKey, "\r\n\t ") {
		return credentialSettings{}, fmt.Errorf("api_key must not contain whitespace")
	}
	baseURL := strings.TrimSpace(os.ExpandEnv(firstStringField(record, "base_url", "baseUrl", "base-url")))
	if baseURL != "" {
		settings.BaseURL = baseURL
	}
	settings.BaseURL = strings.TrimRight(settings.BaseURL, "/")
	parsedURL, errURL := url.Parse(settings.BaseURL)
	if errURL != nil || parsedURL.Host == "" || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return credentialSettings{}, fmt.Errorf("base_url must be an http(s) URL")
	}
	timeoutText := strings.TrimSpace(os.ExpandEnv(firstStringField(record, "request_timeout", "requestTimeout", "request-timeout")))
	if timeoutText != "" {
		timeout, errParse := time.ParseDuration(timeoutText)
		if errParse != nil || timeout <= 0 {
			return credentialSettings{}, fmt.Errorf("request_timeout must be a positive duration")
		}
		settings.Timeout = timeout
	}
	cookieText := os.ExpandEnv(firstStringField(record, "console_cookie", "consoleCookie", "console-cookie", "cookie"))
	settings.ConsoleCookie = normalizeConsoleCookie(cookieText)
	return settings, nil
}

func credentialSettingsFromRaw(raw []byte) (credentialSettings, map[string]any, error) {
	var record map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &record) != nil || record == nil {
		return credentialSettings{}, nil, fmt.Errorf("invalid TypeSafe auth JSON")
	}
	settings, errSettings := credentialSettingsFromRecord(record)
	if errSettings != nil {
		return credentialSettings{}, record, errSettings
	}
	return settings, record, nil
}

func credentialIDForRecord(record map[string]any, apiKey string) string {
	if id := firstStringField(record, "id"); id != "" {
		return id
	}
	sum := sha256.Sum256([]byte(apiKey))
	return "typesafe-key-" + hex.EncodeToString(sum[:16])
}

func stripYAMLComment(value string) string {
	var quote byte
	for index := 0; index < len(value); index++ {
		ch := value[index]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == '#' && (index == 0 || value[index-1] == ' ' || value[index-1] == '\t') {
			return strings.TrimSpace(value[:index])
		}
	}
	return value
}

func stripYAMLQuotes(value string) string {
	if len(value) >= 2 {
		if value[0] == '\'' && value[len(value)-1] == '\'' {
			return strings.ReplaceAll(value[1:len(value)-1], "''", "'")
		}
		if value[0] == '"' && value[len(value)-1] == '"' {
			if decoded, errUnquote := strconv.Unquote(value); errUnquote == nil {
				return decoded
			}
			return value[1 : len(value)-1]
		}
	}
	return value
}

func callHost(method string, payload []byte) ([]byte, error) {
	cMethod := C.CString(method)
	defer C.free(unsafe.Pointer(cMethod))
	var requestPtr *C.uint8_t
	if len(payload) > 0 {
		buffer := C.CBytes(payload)
		if buffer == nil {
			return nil, errors.New("host callback allocation failed")
		}
		defer C.free(buffer)
		requestPtr = (*C.uint8_t)(buffer)
	}
	var response C.cliproxy_buffer
	if rc := C.call_host_api(cMethod, requestPtr, C.size_t(len(payload)), &response); rc != 0 {
		return nil, fmt.Errorf("host callback %s failed", method)
	}
	if response.ptr == nil || response.len == 0 {
		return nil, nil
	}
	out := C.GoBytes(response.ptr, C.int(response.len))
	C.free_host_buffer(response.ptr, response.len)
	return out, nil
}

type hostEnvelope struct {
	OK    bool `json:"ok"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type lifecycleRequest struct {
	ConfigYAML []byte `json:"config_yaml"`
}

func handleLifecycle(raw []byte) []byte {
	var request lifecycleRequest
	if len(raw) > 0 {
		if errUnmarshal := json.Unmarshal(raw, &request); errUnmarshal != nil {
			return errorEnvelope("invalid_request", "malformed lifecycle request", 0, 0)
		}
	}
	cfg, errConfig := parseLifecycleConfig(request.ConfigYAML)
	if errConfig != nil {
		return errorEnvelope("invalid_config", errConfig.Error(), 0, 0)
	}
	state.mu.Lock()
	state.cfg = cfg
	state.mu.Unlock()
	return registrationEnvelope()
}

type authData struct {
	Provider    string
	ID          string
	FileName    string
	Label       string
	Prefix      string
	ProxyURL    string
	Disabled    bool
	StorageJSON []byte
	Metadata    map[string]any
	Attributes  map[string]string
}

type authParseResponse struct {
	Handled bool
	Auth    authData
}

type authParseRequest struct {
	Provider string
	Path     string
	FileName string
	RawJSON  []byte
}

type authRefreshRequest struct {
	AuthID       string
	AuthProvider string
	StorageJSON  []byte
	Metadata     map[string]any
	Attributes   map[string]string
}

type authRefreshResponse struct {
	Auth authData
}

func sanitizedAuthMetadata(record map[string]any) map[string]any {
	metadata := make(map[string]any, len(record))
	for key, value := range record {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "api_key", "apikey", "api-key", "key", "console_cookie", "consolecookie", "console-cookie", "cookie":
			continue
		default:
			metadata[key] = value
		}
	}
	return metadata
}

func handleAuthParse(raw []byte) []byte {
	var request authParseRequest
	if len(raw) > 0 && json.Unmarshal(raw, &request) != nil {
		return errorEnvelope("invalid_request", "malformed auth parse request", 0, 0)
	}
	var record map[string]any
	if errUnmarshal := json.Unmarshal(request.RawJSON, &record); errUnmarshal != nil {
		if request.Provider == providerID {
			return errorEnvelope("auth_failure", "invalid TypeSafe auth record", 0, 0)
		}
		return okEnvelope(authParseResponse{Handled: false})
	}
	recordType, _ := record["type"].(string)
	if recordType != providerID && request.Provider != providerID {
		return okEnvelope(authParseResponse{Handled: false})
	}
	if recordType != providerID {
		return errorEnvelope("auth_failure", "TypeSafe auth record has wrong type", 0, 0)
	}
	settings, errSettings := credentialSettingsFromRecord(record)
	if errSettings != nil {
		return errorEnvelope("auth_failure", errSettings.Error(), 0, 0)
	}
	id := credentialIDForRecord(record, settings.APIKey)
	label := firstStringField(record, "label")
	if label == "" {
		label = pluginName
	}
	disabled, _ := record["disabled"].(bool)
	prefix := firstStringField(record, "prefix")
	proxyURL := firstStringField(record, "proxy_url", "proxyUrl", "proxy-url")
	return okEnvelope(authParseResponse{Handled: true, Auth: authData{
		Provider:    providerID,
		ID:          id,
		FileName:    request.FileName,
		Label:       label,
		Prefix:      prefix,
		ProxyURL:    proxyURL,
		Disabled:    disabled,
		StorageJSON: request.RawJSON,
		Metadata:    sanitizedAuthMetadata(record),
		Attributes: map[string]string{
			"api_key": settings.APIKey,
		},
	}})
}

func handleAuthRefresh(raw []byte) []byte {
	var request authRefreshRequest
	if len(raw) > 0 && json.Unmarshal(raw, &request) != nil {
		return errorEnvelope("invalid_request", "malformed auth refresh request", 0, 0)
	}
	id := strings.TrimSpace(request.AuthID)
	label := pluginName
	prefix := ""
	proxyURL := ""
	disabled := false
	attributes := map[string]string{}
	if len(request.StorageJSON) > 0 {
		settings, record, errSettings := credentialSettingsFromRaw(request.StorageJSON)
		if errSettings != nil {
			return errorEnvelope("auth_failure", errSettings.Error(), 0, 0)
		}
		if id == "" {
			id = credentialIDForRecord(record, settings.APIKey)
		}
		if value := firstStringField(record, "label"); value != "" {
			label = value
		}
		prefix = firstStringField(record, "prefix")
		proxyURL = firstStringField(record, "proxy_url", "proxyUrl", "proxy-url")
		disabled, _ = record["disabled"].(bool)
		attributes = map[string]string{"api_key": settings.APIKey}
	} else {
		if id == "" {
			id = authID
		}
		attributes = request.Attributes
	}
	return okEnvelope(authRefreshResponse{Auth: authData{
		Provider:    providerID,
		ID:          id,
		Label:       label,
		Prefix:      prefix,
		ProxyURL:    proxyURL,
		Disabled:    disabled,
		StorageJSON: request.StorageJSON,
		Metadata:    request.Metadata,
		Attributes:  attributes,
	}})
}

type modelAuthRequest struct {
	AuthProvider string
	AuthID       string
	Attributes   map[string]string
}

func handleModels(method string, raw []byte) []byte {
	if method == "model.for_auth" {
		var request modelAuthRequest
		if len(raw) > 0 && json.Unmarshal(raw, &request) != nil {
			return errorEnvelope("invalid_request", "malformed model request", 0, 0)
		}
		if request.AuthProvider != "" && request.AuthProvider != providerID {
			return okEnvelope(modelResponse{Provider: providerID})
		}
	}
	return okEnvelope(modelResponse{Provider: providerID, Models: typesafeModels()})
}

type executorRequest struct {
	AuthID          string
	AuthProvider    string
	Model           string
	Format          string
	Stream          bool
	Alt             string
	Headers         http.Header
	OriginalRequest []byte
	SourceFormat    string
	Payload         []byte
	Metadata        map[string]any
	StorageJSON     []byte
	AuthMetadata    map[string]any
	AuthAttributes  map[string]string
	HostCallbackID  string `json:"host_callback_id,omitempty"`
}

type executorResponse struct {
	Payload []byte
	Headers http.Header
}

func extractMessage(body []byte) string {
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) == nil {
		if value, ok := parsed["error"].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
		if nested, ok := parsed["error"].(map[string]any); ok {
			if value, ok := nested["message"].(string); ok && strings.TrimSpace(value) != "" {
				return value
			}
		}
		if value, ok := parsed["message"].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
		if value, ok := parsed["detail"].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
		if details, ok := parsed["detail"].([]any); ok && len(details) > 0 {
			parts := make([]string, 0, len(details))
			for _, detail := range details {
				if entry, ok := detail.(map[string]any); ok {
					if message, ok := entry["msg"].(string); ok {
						parts = append(parts, message)
					}
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "; ")
			}
		}
	}
	text := strings.TrimSpace(string(body))
	if len(text) > maxErrorBody {
		text = text[:maxErrorBody]
	}
	if text == "" {
		return "TypeSafe request failed"
	}
	return text
}

func parseRetryAfter(header http.Header) int {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return 0
	}
	if seconds, errAtoi := strconv.Atoi(value); errAtoi == nil && seconds > 0 {
		return seconds
	}
	if when, errTime := http.ParseTime(value); errTime == nil {
		if delta := time.Until(when); delta > 0 {
			return int(delta.Seconds()) + 1
		}
	}
	return 0
}

func buildTypeSafePayload(request executorRequest) (map[string]any, error) {
	var payload map[string]any
	if errUnmarshal := json.Unmarshal(request.Payload, &payload); errUnmarshal != nil || payload == nil {
		return nil, errors.New("invalid openai-decisions payload")
	}
	questions, present := payload["typesafe_questions"]
	if !present {
		return nil, errors.New("TypeSafe requests must be sent to /v1/systemone in TypeSafe format")
	}
	delete(payload, "typesafe_questions")
	if _, hasState := payload["state"]; hasState {
		delete(payload, "input")
	} else if input, hasInput := payload["input"]; hasInput {
		payload["state"] = input
		delete(payload, "input")
	}
	if questions == nil {
		delete(payload, "questions")
	} else if _, ok := questions.(map[string]any); !ok {
		return nil, errors.New("questions must be an object keyed by question name")
	} else {
		payload["questions"] = questions
	}
	model, _ := payload["model"].(string)
	if strings.TrimSpace(model) == "" {
		model = strings.TrimSpace(request.Model)
		if model != "" {
			payload["model"] = model
		}
	}
	if strings.TrimSpace(model) == "" {
		return nil, errors.New("model must be a non-empty string")
	}
	return payload, nil
}

func resolveRequestCredential(request executorRequest) (credentialSettings, error) {
	if len(request.StorageJSON) > 0 {
		settings, _, errSettings := credentialSettingsFromRaw(request.StorageJSON)
		if errSettings != nil {
			return credentialSettings{}, errSettings
		}
		return settings, nil
	}
	apiKey := strings.TrimSpace(request.AuthAttributes["api_key"])
	if apiKey == "" {
		return credentialSettings{}, fmt.Errorf("TypeSafe auth file has no api_key")
	}
	settings := credentialSettings{APIKey: apiKey, BaseURL: defaultBaseURL, Timeout: defaultTimeout}
	if baseURL := strings.TrimSpace(request.AuthAttributes["base_url"]); baseURL != "" {
		settings.BaseURL = strings.TrimRight(baseURL, "/")
	}
	if cookie := normalizeConsoleCookie(request.AuthAttributes["console_cookie"]); cookie != "" {
		settings.ConsoleCookie = cookie
	}
	return settings, nil
}

func handleExecute(raw []byte) []byte {
	var request executorRequest
	if errUnmarshal := json.Unmarshal(raw, &request); errUnmarshal != nil {
		return errorEnvelope("invalid_request", "malformed executor request", 400, 0)
	}
	if request.Stream {
		return errorEnvelope("request_scoped", "TypeSafe decisions do not support streaming", 400, 0)
	}
	settings, errSettings := resolveRequestCredential(request)
	if errSettings != nil {
		return errorEnvelope("request_scoped", errSettings.Error(), 401, 0)
	}
	payload, errPayload := buildTypeSafePayload(request)
	if errPayload != nil {
		return errorEnvelope("request_scoped", errPayload.Error(), 400, 0)
	}
	body, errMarshal := json.Marshal(payload)
	if errMarshal != nil {
		return errorEnvelope("request_scoped", "failed to encode TypeSafe request", 400, 0)
	}
	target := settings.BaseURL + "/v1/systemone"
	httpRequest, errRequest := http.NewRequest(http.MethodPost, target, strings.NewReader(string(body)))
	if errRequest != nil {
		return errorEnvelope("request_scoped", "invalid TypeSafe upstream URL", 502, 0)
	}
	httpRequest.Header.Set("Authorization", "Bearer "+settings.APIKey)
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")
	for _, name := range []string{"TypeSafe-Danger-Zone-Long-Context", "X-TypeSafe-SDK"} {
		if value := request.Headers.Get(name); value != "" {
			httpRequest.Header.Set(name, value)
		}
	}
	client := &http.Client{Timeout: settings.Timeout}
	httpResponse, errDo := client.Do(httpRequest)
	if errDo != nil {
		recordUsage(request.AuthID, false, 0, 0)
		return errorEnvelope("request_scoped", "TypeSafe upstream request failed: "+errDo.Error(), 502, 0)
	}
	defer httpResponse.Body.Close()
	responseBody, errRead := io.ReadAll(httpResponse.Body)
	if errRead != nil {
		recordUsage(request.AuthID, false, 0, 0)
		return errorEnvelope("request_scoped", "failed to read TypeSafe response", 502, 0)
	}
	if httpResponse.StatusCode < 200 || httpResponse.StatusCode >= 300 {
		recordUsage(request.AuthID, false, 0, 0)
		retryAfter := parseRetryAfter(httpResponse.Header)
		return errorEnvelope("request_scoped", extractMessage(responseBody), httpResponse.StatusCode, retryAfter)
	}
	inputTokens, outputTokens := extractUsage(responseBody)
	recordUsage(request.AuthID, true, inputTokens, outputTokens)
	headers := http.Header{}
	if contentType := httpResponse.Header.Get("Content-Type"); contentType != "" {
		headers.Set("Content-Type", contentType)
	} else {
		headers.Set("Content-Type", "application/json")
	}
	if requestID := httpResponse.Header.Get("X-TypeSafe-Request-Id"); requestID != "" {
		headers.Set("X-TypeSafe-Request-Id", requestID)
	}
	return okEnvelope(executorResponse{Payload: responseBody, Headers: headers})
}

type authLoginStartRequest struct {
	Provider string
	BaseURL  string
	Metadata map[string]any
}

type authLoginPollRequest struct {
	Provider string
	State    string
	Metadata map[string]any
}

type loginStartResponse struct {
	Provider  string
	URL       string
	State     string
	ExpiresAt time.Time
}

type loginPollResponse struct {
	Status  string
	Message string
	Auth    authData
}

var loginStates = struct {
	mu      sync.Mutex
	entries map[string]time.Time
}{entries: make(map[string]time.Time)}

func pruneLoginStates(now time.Time) {
	for state, expiry := range loginStates.entries {
		if now.After(expiry) {
			delete(loginStates.entries, state)
		}
	}
}

func newLoginState() (string, error) {
	buffer := make([]byte, 16)
	if _, errRead := rand.Read(buffer); errRead != nil {
		return "", errRead
	}
	return "typesafe-" + hex.EncodeToString(buffer), nil
}

func handleLoginStart(raw []byte) []byte {
	var request authLoginStartRequest
	if len(raw) > 0 && json.Unmarshal(raw, &request) != nil {
		return errorEnvelope("invalid_request", "malformed login start request", 0, 0)
	}
	state, errState := newLoginState()
	if errState != nil {
		return errorEnvelope("plugin_error", "failed to create login state", 0, 0)
	}
	now := time.Now()
	loginStates.mu.Lock()
	pruneLoginStates(now)
	loginStates.entries[state] = now.Add(30 * time.Minute)
	loginStates.mu.Unlock()
	return okEnvelope(loginStartResponse{
		Provider:  providerID,
		URL:       resourcePathSuffix + "/status?connect=1&state=" + url.QueryEscape(state),
		State:     state,
		ExpiresAt: now.Add(30 * time.Minute),
	})
}

func handleLoginPoll(raw []byte) []byte {
	var request authLoginPollRequest
	if len(raw) > 0 && json.Unmarshal(raw, &request) != nil {
		return errorEnvelope("invalid_request", "malformed login poll request", 0, 0)
	}
	now := time.Now()
	loginStates.mu.Lock()
	pruneLoginStates(now)
	expiry, exists := loginStates.entries[request.State]
	loginStates.mu.Unlock()
	if !exists || now.After(expiry) {
		return okEnvelope(loginPollResponse{Status: "error", Message: "TypeSafe connection session expired; start again from OAuth page"})
	}
	loginStates.mu.Lock()
	delete(loginStates.entries, request.State)
	loginStates.mu.Unlock()
	return okEnvelope(loginPollResponse{
		Status:  "error",
		Message: "TypeSafe credentials are managed per auth file: create or edit one on the TypeSafe page",
	})
}

type managementRoute struct {
	Method string
	Path   string
}

type managementResource struct {
	Path        string
	Menu        string
	Description string
}

type managementRegistration struct {
	Routes    []managementRoute    `json:"routes,omitempty"`
	Resources []managementResource `json:"resources,omitempty"`
}

type managementRequest struct {
	Method  string
	Path    string
	Headers http.Header
	Query   map[string][]string
	Body    []byte
}

type managementResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
}

type pluginModelSummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type pluginStatusResponse struct {
	Plugin   string               `json:"plugin"`
	Provider string               `json:"provider"`
	Enabled  bool                 `json:"enabled"`
	Priority int                  `json:"priority"`
	Models   []pluginModelSummary `json:"models"`
	Endpoint string               `json:"endpoint"`
}

type connectionTestRequest struct {
	APIKey  string `json:"api-key"`
	BaseURL string `json:"base-url"`
}

type connectionTestResponse struct {
	OK        bool                 `json:"ok"`
	Status    int                  `json:"status,omitempty"`
	LatencyMS int64                `json:"latency_ms"`
	Models    []pluginModelSummary `json:"models,omitempty"`
	Error     string               `json:"error,omitempty"`
	Raw       map[string]any       `json:"-"`
}

func managementHeaders(contentType string) http.Header {
	return http.Header{
		"Content-Type":  []string{contentType},
		"Cache-Control": []string{"no-store"},
	}
}

func managementJSONEnvelope(status int, value any) []byte {
	raw, errMarshal := json.Marshal(value)
	if errMarshal != nil {
		raw = []byte(`{"error":"failed to encode response"}`)
		status = http.StatusInternalServerError
	}
	payload, _ := json.Marshal(managementResponse{
		StatusCode: status,
		Headers:    managementHeaders("application/json; charset=utf-8"),
		Body:       raw,
	})
	return okEnvelope(json.RawMessage(payload))
}

func managementErrorEnvelope(status int, message string) []byte {
	return managementJSONEnvelope(status, map[string]string{"error": message})
}

func statusPayload() pluginStatusResponse {
	cfg := currentConfig()
	models := make([]pluginModelSummary, 0, 2)
	for _, model := range typesafeModels() {
		models = append(models, pluginModelSummary{Name: model.ID, Description: model.Description})
	}
	return pluginStatusResponse{
		Plugin:   "cpa-typesafe",
		Provider: providerID,
		Enabled:  cfg.Enabled,
		Priority: cfg.Priority,
		Models:   models,
		Endpoint: "/v1/systemone",
	}
}

func handleConnectionTest(raw []byte) connectionTestResponse {
	settings := credentialSettings{BaseURL: defaultBaseURL, Timeout: defaultTimeout}
	var override connectionTestRequest
	if len(raw) > 0 && json.Unmarshal(raw, &override) == nil {
		if strings.TrimSpace(override.APIKey) != "" {
			settings.APIKey = strings.TrimSpace(os.ExpandEnv(override.APIKey))
		}
		if strings.TrimSpace(override.BaseURL) != "" {
			settings.BaseURL = strings.TrimRight(strings.TrimSpace(override.BaseURL), "/")
		}
	}
	result := connectionTestResponse{}
	if settings.APIKey == "" {
		result.Error = "api_key is required in the TypeSafe auth file"
		return result
	}
	parsed, errURL := url.Parse(settings.BaseURL)
	if errURL != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		result.Error = "base_url must be an http(s) URL"
		return result
	}
	timeout := settings.Timeout
	if timeout > 30*time.Second {
		timeout = 30 * time.Second
	}
	request, errRequest := http.NewRequest(http.MethodGet, settings.BaseURL+"/v1/models", nil)
	if errRequest != nil {
		result.Error = "invalid TypeSafe URL"
		return result
	}
	request.Header.Set("Authorization", "Bearer "+settings.APIKey)
	request.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: timeout}
	started := time.Now()
	response, errDo := client.Do(request)
	if errDo != nil {
		result.Error = "request failed: " + errDo.Error()
		return result
	}
	defer response.Body.Close()
	body, errRead := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if errRead != nil {
		result.Error = "failed to read response"
		return result
	}
	result.Status = response.StatusCode
	result.LatencyMS = time.Since(started).Milliseconds()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		contentType := strings.ToLower(response.Header.Get("Content-Type"))
		if !strings.Contains(contentType, "json") && strings.HasPrefix(strings.TrimSpace(string(body)), "<") {
			result.Error = fmt.Sprintf("TypeSafe /v1/models returned HTTP %d", response.StatusCode)
		} else {
			result.Error = extractMessage(body)
		}
		return result
	}
	var parsedBody struct {
		Models []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"models"`
	}
	if errJSON := json.Unmarshal(body, &parsedBody); errJSON != nil {
		result.Error = "unexpected response from TypeSafe /v1/models"
		return result
	}
	for _, model := range parsedBody.Models {
		result.Models = append(result.Models, pluginModelSummary{Name: model.Name, Description: model.Description})
	}
	result.OK = true
	return result
}

func handleManagement(raw []byte) []byte {
	var request managementRequest
	if len(raw) > 0 && json.Unmarshal(raw, &request) != nil {
		return errorEnvelope("invalid_request", "malformed management request", 0, 0)
	}
	path := strings.TrimRight(strings.TrimSpace(request.Path), "/")
	method := strings.ToUpper(strings.TrimSpace(request.Method))
	if method == http.MethodGet && (path == resourcePathSuffix+"/status" || path == resourcePathSuffix) {
		payload, _ := json.Marshal(managementResponse{
			StatusCode: http.StatusOK,
			Headers:    managementHeaders("text/html; charset=utf-8"),
			Body:       managementUI,
		})
		return okEnvelope(json.RawMessage(payload))
	}
	if method == http.MethodGet && path == managementPathPrefix+"/status" {
		return managementJSONEnvelope(http.StatusOK, statusPayload())
	}
	if method == http.MethodPost && path == managementPathPrefix+"/test" {
		result := handleConnectionTest(request.Body)
		status := http.StatusOK
		if !result.OK && result.Status == 0 {
			status = http.StatusOK
		}
		return managementJSONEnvelope(status, result)
	}
	return managementErrorEnvelope(http.StatusNotFound, "unknown TypeSafe management route")
}

type usageStats struct {
	Requests           int64     `json:"requests"`
	SuccessfulRequests int64     `json:"successful_requests"`
	FailedRequests     int64     `json:"failed_requests"`
	InputTokens        int64     `json:"input_tokens"`
	OutputTokens       int64     `json:"output_tokens"`
	CostUSD            float64   `json:"cost_usd"`
	UpdatedAt          time.Time `json:"updated_at,omitempty"`
}

type usageStore struct {
	Credentials map[string]usageStats `json:"credentials"`
}

var usageFileMu sync.Mutex

const typesafeInputPricePerMTok = 0.042

func typesafeStateDir() string {
	if dir := strings.TrimSpace(os.Getenv("TYPESAFE_STATE_DIR")); dir != "" {
		return dir
	}
	base := strings.TrimSpace(os.Getenv("XDG_STATE_HOME"))
	if base == "" {
		if home, errHome := os.UserHomeDir(); errHome == nil && strings.TrimSpace(home) != "" {
			base = filepath.Join(home, ".local", "state")
		}
	}
	if base != "" {
		return filepath.Join(base, "cpa-typesafe")
	}
	return "cpa-typesafe-state"
}

func resolveUsageFile() string {
	if path := strings.TrimSpace(os.Getenv("TYPESAFE_USAGE_FILE")); path != "" {
		return path
	}
	return filepath.Join(typesafeStateDir(), "typesafe-usage.json")
}

func readUsageStore(path string) usageStore {
	store := usageStore{Credentials: make(map[string]usageStats)}
	raw, errRead := os.ReadFile(path)
	if errRead != nil {
		return store
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return store
	}
	if credentialsRaw, ok := envelope["credentials"]; ok {
		var stored map[string]usageStats
		if json.Unmarshal(credentialsRaw, &stored) == nil && stored != nil {
			store.Credentials = stored
		}
		return store
	}
	var legacy usageStats
	if json.Unmarshal(raw, &legacy) == nil {
		store.Credentials["typesafe"] = legacy
	}
	return store
}

func writeUsageStore(path string, store usageStore) {
	if store.Credentials == nil {
		store.Credentials = make(map[string]usageStats)
	}
	raw, errMarshal := json.MarshalIndent(store, "", "  ")
	if errMarshal != nil {
		return
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o700)
	}
	temp := path + ".tmp"
	if errWrite := os.WriteFile(temp, raw, 0o600); errWrite != nil {
		return
	}
	if errRename := os.Rename(temp, path); errRename != nil {
		_ = os.Remove(temp)
	}
}

func readUsageStatsFor(path, authID string) usageStats {
	store := readUsageStore(path)
	authID = strings.TrimSpace(authID)
	if stats, ok := store.Credentials[authID]; ok {
		return stats
	}
	if authID == "" {
		if stats, ok := store.Credentials["typesafe"]; ok {
			return stats
		}
	}
	return usageStats{}
}

func extractUsage(body []byte) (int64, int64) {
	var parsed struct {
		Usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return 0, 0
	}
	input := parsed.Usage.InputTokens
	output := parsed.Usage.OutputTokens
	if input < 0 {
		input = 0
	}
	if output < 0 {
		output = 0
	}
	return input, output
}

func withUsageLock(path string, fn func()) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o700)
	}
	lockFile, errOpen := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if errOpen != nil {
		fn()
		return
	}
	defer lockFile.Close()
	if errLock := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); errLock == nil {
		defer func() { _ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) }()
	}
	fn()
}

func canonicalAuthID(authID string) string {
	id := strings.TrimSpace(authID)
	if strings.HasSuffix(strings.ToLower(id), ".json") {
		id = strings.TrimSpace(id[:len(id)-len(".json")])
	}
	if id == "" {
		return "typesafe"
	}
	return id
}

func recordUsage(authID string, success bool, inputTokens, outputTokens int64) {
	path := resolveUsageFile()
	authID = canonicalAuthID(authID)
	usageFileMu.Lock()
	defer usageFileMu.Unlock()
	withUsageLock(path, func() {
		store := readUsageStore(path)
		stats := store.Credentials[authID]
		stats.Requests++
		if success {
			stats.SuccessfulRequests++
			if inputTokens > 0 {
				stats.InputTokens += inputTokens
				stats.CostUSD = float64(stats.InputTokens) * typesafeInputPricePerMTok / 1_000_000
			}
			if outputTokens > 0 {
				stats.OutputTokens += outputTokens
			}
		} else {
			stats.FailedRequests++
		}
		stats.UpdatedAt = time.Now().UTC()
		store.Credentials[authID] = stats
		writeUsageStore(path, store)
	})
}

type quotaDescribeResponse struct {
	SupportedProviders []string `json:"supported_providers,omitempty"`
	DisplayName        string   `json:"display_name,omitempty"`
	SupportsReset      bool     `json:"supports_reset,omitempty"`
}

type quotaFetchRequest struct {
	AuthIndex      string            `json:"auth_index"`
	AuthID         string            `json:"auth_id"`
	Provider       string            `json:"provider"`
	StorageJSON    []byte            `json:"storage_json,omitempty"`
	Metadata       map[string]any    `json:"metadata,omitempty"`
	Attributes     map[string]string `json:"attributes,omitempty"`
	HostCallbackID string            `json:"host_callback_id,omitempty"`
}

type quotaSubscription struct {
	Plan     string `json:"plan,omitempty"`
	TierName string `json:"tierName,omitempty"`
	TierID   string `json:"tierId,omitempty"`
}

type quotaMetric struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Value    float64 `json:"value"`
	Unit     string  `json:"unit,omitempty"`
	Format   string  `json:"format,omitempty"`
	Currency string  `json:"currency,omitempty"`
}

type quotaBucket struct {
	Window            string  `json:"window,omitempty"`
	RemainingFraction float64 `json:"remainingFraction"`
	ResetTime         string  `json:"resetTime,omitempty"`
	Description       string  `json:"description,omitempty"`
}

type quotaGroup struct {
	DisplayName string        `json:"displayName,omitempty"`
	Buckets     []quotaBucket `json:"buckets,omitempty"`
}

type quotaFetchResponse struct {
	Subscription       *quotaSubscription `json:"subscription,omitempty"`
	Summary            []quotaMetric      `json:"summary,omitempty"`
	ServerTimeOffsetMs int64              `json:"serverTimeOffsetMs,omitempty"`
	Groups             []quotaGroup       `json:"groups,omitempty"`
}

func normalizeConsoleCookie(raw string) string {
	value := strings.TrimSpace(raw)
	if len(value) >= 7 && strings.EqualFold(value[:7], "cookie:") {
		value = strings.TrimSpace(value[7:])
	}
	if value == "" {
		return ""
	}
	value = strings.Join(strings.Fields(value), " ")
	if strings.ContainsAny(value, "\r\n\x00") {
		return ""
	}
	return value
}

func consoleCookieCachePath() string {
	if path := strings.TrimSpace(os.Getenv("TYPESAFE_CONSOLE_COOKIE_FILE")); path != "" {
		return path
	}
	if usageFile := strings.TrimSpace(os.Getenv("TYPESAFE_USAGE_FILE")); usageFile != "" {
		return filepath.Join(filepath.Dir(usageFile), "typesafe-console-cookie.json")
	}
	return filepath.Join(typesafeStateDir(), "typesafe-console-cookie.json")
}

func cookieBaseHash(cookie string) string {
	sum := sha256.Sum256([]byte(cookie))
	return hex.EncodeToString(sum[:])
}

type consoleCookieCacheEntry struct {
	BaseHash  string    `json:"base_hash"`
	Cookie    string    `json:"cookie"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

type consoleCookieCache struct {
	Credentials map[string]consoleCookieCacheEntry `json:"credentials"`
}

func effectiveConsoleCookie(settings credentialSettings, authID string) string {
	base := strings.TrimSpace(settings.ConsoleCookie)
	if base == "" {
		return ""
	}
	authID = canonicalAuthID(authID)
	path := consoleCookieCachePath()
	var cache consoleCookieCache
	if raw, errRead := os.ReadFile(path); errRead == nil && json.Unmarshal(raw, &cache) == nil {
		if entry, ok := cache.Credentials[strings.TrimSpace(authID)]; ok {
			if entry.BaseHash == cookieBaseHash(base) && strings.TrimSpace(entry.Cookie) != "" {
				return strings.TrimSpace(entry.Cookie)
			}
		}
	}
	return base
}

func saveConsoleCookie(authID, baseCookie, updatedCookie string) {
	authID = canonicalAuthID(authID)
	path := consoleCookieCachePath()
	usageFileMu.Lock()
	defer usageFileMu.Unlock()
	withUsageLock(path, func() {
		var cache consoleCookieCache
		if raw, errRead := os.ReadFile(path); errRead == nil && json.Unmarshal(raw, &cache) == nil {
			if cache.Credentials == nil {
				cache.Credentials = make(map[string]consoleCookieCacheEntry)
			}
		} else {
			cache.Credentials = make(map[string]consoleCookieCacheEntry)
		}
		cache.Credentials[strings.TrimSpace(authID)] = consoleCookieCacheEntry{
			BaseHash:  cookieBaseHash(strings.TrimSpace(baseCookie)),
			Cookie:    strings.TrimSpace(updatedCookie),
			UpdatedAt: time.Now().UTC(),
		}
		raw, errMarshal := json.MarshalIndent(cache, "", "  ")
		if errMarshal != nil {
			return
		}
		dir := filepath.Dir(path)
		if dir != "" && dir != "." {
			_ = os.MkdirAll(dir, 0o700)
		}
		temp := path + ".tmp"
		if errWrite := os.WriteFile(temp, raw, 0o600); errWrite != nil {
			return
		}
		if errRename := os.Rename(temp, path); errRename != nil {
			_ = os.Remove(temp)
		}
	})
}

func mergeSetCookieHeader(cookieHeader string, setCookies []string) string {
	if len(setCookies) == 0 {
		return cookieHeader
	}
	order := make([]string, 0)
	values := make(map[string]string)
	for _, part := range strings.Split(cookieHeader, ";") {
		pair := strings.TrimSpace(part)
		index := strings.Index(pair, "=")
		if index <= 0 {
			continue
		}
		name := strings.TrimSpace(pair[:index])
		if name == "" {
			continue
		}
		if _, exists := values[name]; !exists {
			order = append(order, name)
		}
		values[name] = strings.TrimSpace(pair[index+1:])
	}
	for _, line := range setCookies {
		parts := strings.Split(line, ";")
		if len(parts) == 0 {
			continue
		}
		pair := strings.TrimSpace(parts[0])
		index := strings.Index(pair, "=")
		if index <= 0 {
			continue
		}
		name := strings.TrimSpace(pair[:index])
		value := strings.TrimSpace(pair[index+1:])
		expired := value == ""
		for _, attribute := range parts[1:] {
			lower := strings.ToLower(strings.TrimSpace(attribute))
			if strings.HasPrefix(lower, "max-age=") {
				if seconds, errAtoi := strconv.Atoi(strings.TrimSpace(lower[len("max-age="):])); errAtoi == nil && seconds <= 0 {
					expired = true
				}
			}
		}
		if expired {
			delete(values, name)
			continue
		}
		if _, exists := values[name]; !exists {
			order = append(order, name)
		}
		values[name] = value
	}
	out := make([]string, 0, len(order))
	for _, name := range order {
		if value, ok := values[name]; ok && value != "" {
			out = append(out, name+"="+value)
		}
	}
	return strings.Join(out, "; ")
}

type typeSafeCredit struct {
	Amount    float64 `json:"amount"`
	Remaining float64 `json:"remaining"`
	ExpiresAt string  `json:"expiresAt"`
}

type typeSafeBilling struct {
	Spent      *float64         `json:"spent"`
	Balance    *float64         `json:"balance"`
	Plan       string           `json:"plan"`
	CycleLabel string           `json:"cycleLabel"`
	Credits    []typeSafeCredit `json:"credits"`
}

type typeSafeBillingOverview struct {
	Billing *typeSafeBilling `json:"billing"`
}

func humanizeBillingPlan(plan string) string {
	value := strings.TrimSpace(plan)
	if value == "" {
		return "TypeSafe Jev"
	}
	if strings.EqualFold(value, "free_plan") {
		return "Free"
	}
	parts := strings.FieldsFunc(value, func(r rune) bool { return r == '_' || r == '-' })
	for index, part := range parts {
		if part == "" {
			continue
		}
		parts[index] = strings.ToUpper(part[:1]) + strings.ToLower(part[1:])
	}
	joined := strings.Join(parts, " ")
	if joined == "" {
		return "TypeSafe Jev"
	}
	return joined
}

func consoleQuotaResponse(settings credentialSettings, cookie, authID string) []byte {
	request, errRequest := http.NewRequest(http.MethodGet, consoleBillingURL, nil)
	if errRequest != nil {
		return errorEnvelope("request_scoped", "invalid TypeSafe console URL", 502, 0)
	}
	request.Header.Set("Cookie", cookie)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Origin", "https://console.typesafe.ai")
	request.Header.Set("Referer", "https://console.typesafe.ai/billing")
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	request.Header.Set("Sec-Fetch-Mode", "cors")
	request.Header.Set("Sec-Fetch-Dest", "empty")
	request.Header.Set("User-Agent", consoleUserAgent)
	timeout := settings.Timeout
	if timeout > 20*time.Second {
		timeout = 20 * time.Second
	}
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, errDo := client.Do(request)
	if errDo != nil {
		return errorEnvelope("request_scoped", "TypeSafe console request failed: "+errDo.Error(), 502, 0)
	}
	defer response.Body.Close()
	body, errRead := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if errRead != nil {
		return errorEnvelope("request_scoped", "failed to read TypeSafe console response", 502, 0)
	}
	expiredMessage := "TypeSafe console session expired or invalid. Paste a fresh Cookie header from console.typesafe.ai/billing into the auth file console_cookie."
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return errorEnvelope("request_scoped", expiredMessage, 401, 0)
	}
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		location := strings.ToLower(response.Header.Get("Location"))
		if location == "" || strings.Contains(location, "login") || strings.Contains(location, "auth") || strings.Contains(location, "sso") || strings.Contains(location, "sign") {
			return errorEnvelope("request_scoped", expiredMessage, 401, 0)
		}
		return errorEnvelope("request_scoped", fmt.Sprintf("TypeSafe console redirected unexpectedly (HTTP %d)", response.StatusCode), 502, 0)
	}
	if response.StatusCode == http.StatusTooManyRequests {
		return errorEnvelope("request_scoped", "TypeSafe console rate limit reached", 429, parseRetryAfter(response.Header))
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message := fmt.Sprintf("TypeSafe console returned HTTP %d", response.StatusCode)
		if strings.Contains(strings.ToLower(response.Header.Get("Content-Type")), "json") {
			message = extractMessage(body)
		}
		return errorEnvelope("request_scoped", message, 502, 0)
	}
	if strings.HasPrefix(strings.TrimSpace(string(body)), "<") {
		return errorEnvelope("request_scoped", expiredMessage, 401, 0)
	}
	var overview typeSafeBillingOverview
	if json.Unmarshal(body, &overview) != nil || overview.Billing == nil || overview.Billing.Spent == nil || overview.Billing.Balance == nil {
		return errorEnvelope("request_scoped", "TypeSafe billing overview returned an unexpected response", 502, 0)
	}
	if setCookies := response.Header.Values("Set-Cookie"); len(setCookies) > 0 {
		merged := mergeSetCookieHeader(cookie, setCookies)
		if merged != cookie && merged != "" {
			saveConsoleCookie(authID, settings.ConsoleCookie, merged)
		}
	}
	billing := overview.Billing
	planLabel := humanizeBillingPlan(billing.Plan)
	cycleLabel := strings.TrimSpace(billing.CycleLabel)
	spentLabel := "Spent"
	if cycleLabel != "" {
		spentLabel = "Spent (" + cycleLabel + ")"
	}
	summary := []quotaMetric{
		{Key: "balance", Label: "Balance", Value: *billing.Balance, Format: "currency", Currency: "USD"},
		{Key: "spent", Label: spentLabel, Value: *billing.Spent, Format: "currency", Currency: "USD"},
	}
	path := resolveUsageFile()
	usageFileMu.Lock()
	var stats usageStats
	withUsageLock(path, func() { stats = readUsageStatsFor(path, authID) })
	usageFileMu.Unlock()
	if stats.Requests > 0 {
		summary = append(summary,
			quotaMetric{Key: "input_tokens", Label: "Input tokens (tracked)", Value: float64(stats.InputTokens), Format: "number"},
			quotaMetric{Key: "requests", Label: "Requests (tracked)", Value: float64(stats.Requests), Format: "number"},
		)
	}
	groups := make([]quotaGroup, 0)
	buckets := make([]quotaBucket, 0)
	for _, credit := range billing.Credits {
		if credit.Amount <= 0 || credit.Remaining <= 0 || strings.TrimSpace(credit.ExpiresAt) == "" {
			continue
		}
		fraction := credit.Remaining / credit.Amount
		if fraction < 0 {
			fraction = 0
		}
		if fraction > 1 {
			fraction = 1
		}
		buckets = append(buckets, quotaBucket{
			Window:            "credit",
			RemainingFraction: fraction,
			ResetTime:         credit.ExpiresAt,
			Description:       fmt.Sprintf("Credit: $%.2f of $%.2f remaining", credit.Remaining, credit.Amount),
		})
		if len(buckets) >= 24 {
			break
		}
	}
	if len(buckets) > 0 {
		groups = append(groups, quotaGroup{DisplayName: "Credits", Buckets: buckets})
	}
	return okEnvelope(quotaFetchResponse{
		Subscription: &quotaSubscription{Plan: planLabel, TierName: "TypeSafe Jev"},
		Summary:      summary,
		Groups:       groups,
	})
}

func handleQuotaFetch(raw []byte) []byte {
	var request quotaFetchRequest
	if len(raw) > 0 && json.Unmarshal(raw, &request) != nil {
		return errorEnvelope("invalid_request", "malformed quota request", 0, 0)
	}
	if request.Provider != "" && request.Provider != providerID {
		return errorEnvelope("request_scoped", "quota provider is not typesafe", 400, 0)
	}
	settings := credentialSettings{BaseURL: defaultBaseURL, Timeout: defaultTimeout}
	if len(request.StorageJSON) > 0 {
		parsed, _, errSettings := credentialSettingsFromRaw(request.StorageJSON)
		if errSettings != nil {
			return errorEnvelope("request_scoped", errSettings.Error(), 400, 0)
		}
		settings = parsed
	} else {
		derived := make(map[string]any, len(request.Metadata)+len(request.Attributes)+1)
		derived["type"] = providerID
		for key, value := range request.Metadata {
			derived[key] = value
		}
		for key, value := range request.Attributes {
			if strings.TrimSpace(value) != "" {
				derived[key] = value
			}
		}
		if apiKey, _ := derived["api_key"].(string); strings.TrimSpace(apiKey) != "" {
			rawDerived, _ := json.Marshal(derived)
			parsed, _, errSettings := credentialSettingsFromRaw(rawDerived)
			if errSettings != nil {
				return errorEnvelope("request_scoped", errSettings.Error(), 400, 0)
			}
			settings = parsed
		}
	}
	authID := canonicalAuthID(request.AuthID)
	if cookie := effectiveConsoleCookie(settings, authID); cookie != "" {
		return consoleQuotaResponse(settings, cookie, authID)
	}
	path := resolveUsageFile()
	usageFileMu.Lock()
	var stats usageStats
	withUsageLock(path, func() {
		stats = readUsageStatsFor(path, authID)
	})
	usageFileMu.Unlock()
	response := quotaFetchResponse{
		Subscription: &quotaSubscription{
			Plan:     "Pay per input token",
			TierName: "TypeSafe Jev",
		},
		Summary: []quotaMetric{
			{Key: "input_tokens", Label: "Input tokens (tracked)", Value: float64(stats.InputTokens), Format: "number"},
			{Key: "output_tokens", Label: "Output tokens (free)", Value: float64(stats.OutputTokens), Format: "number"},
			{Key: "estimated_spend", Label: "Est. spend (tracked)", Value: stats.CostUSD, Format: "currency", Currency: "USD"},
			{Key: "requests", Label: "Requests (tracked)", Value: float64(stats.Requests), Format: "number"},
		},
	}
	return okEnvelope(response)
}

func handleMethod(method string, request []byte) []byte {
	switch method {
	case "plugin.register", "plugin.reconfigure":
		return handleLifecycle(request)
	case "plugin.shutdown", "plugin.quiesce":
		return okEnvelope(map[string]any{})
	case "auth.identifier", "executor.identifier", "quota.identifier":
		return okEnvelope(map[string]string{"identifier": providerID})
	case "quota.describe":
		return okEnvelope(quotaDescribeResponse{
			SupportedProviders: []string{providerID},
			DisplayName:        "TypeSafe Jev usage (tracked locally)",
			SupportsReset:      false,
		})
	case "quota.fetch":
		return handleQuotaFetch(request)
	case "quota.reset":
		return errorEnvelope("unsupported", "TypeSafe usage is read-only", 0, 0)
	case "auth.parse":
		return handleAuthParse(request)
	case "auth.refresh":
		return handleAuthRefresh(request)
	case "auth.login.start":
		return handleLoginStart(request)
	case "auth.login.poll":
		return handleLoginPoll(request)
	case "management.register":
		return okEnvelope(managementRegistration{
			Routes: []managementRoute{
				{Method: "GET", Path: "/plugins/cpa-typesafe/status"},
				{Method: "POST", Path: "/plugins/cpa-typesafe/test"},
			},
			Resources: []managementResource{
				{
					Path:        "/status",
					Menu:        "TypeSafe",
					Description: "TypeSafe (Jev): API key, connection test and System One endpoint",
				},
			},
		})
	case "management.handle":
		return handleManagement(request)
	case "model.static", "model.for_auth":
		return handleModels(method, request)
	case "executor.execute":
		return handleExecute(request)
	case "executor.execute_stream":
		return errorEnvelope("not_implemented", "TypeSafe does not support streaming decisions", 400, 0)
	case "executor.count_tokens", "executor.http_request":
		return errorEnvelope("not_implemented", "TypeSafe does not provide this operation", 400, 0)
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method, 0, 0)
	}
}

func main() {}

//export cliproxy_plugin_init
func cliproxy_plugin_init(host *C.cliproxy_host_api, plugin *C.cliproxy_plugin_api) C.int {
	if plugin == nil {
		return 1
	}
	C.store_host_api(host)
	plugin.abi_version = C.uint32_t(abiVersion)
	plugin.call = C.cliproxy_plugin_call_fn(C.cliproxyPluginCall)
	plugin.free_buffer = C.cliproxy_plugin_free_fn(C.cliproxyPluginFree)
	plugin.shutdown = C.cliproxy_plugin_shutdown_fn(C.cliproxyPluginShutdown)
	return 0
}

//export cliproxyPluginCall
func cliproxyPluginCall(method *C.char, request *C.uint8_t, requestLen C.size_t, response *C.cliproxy_buffer) (rc C.int) {
	if response != nil {
		response.ptr = nil
		response.len = 0
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			writeResponse(response, errorEnvelope("plugin_error", "TypeSafe plugin panic", 0, 0))
			rc = 0
		}
	}()
	if method == nil {
		writeResponse(response, errorEnvelope("invalid_method", "method is required", 0, 0))
		return 0
	}
	var requestBytes []byte
	if request != nil && requestLen > 0 {
		requestBytes = C.GoBytes(unsafe.Pointer(request), C.int(requestLen))
	}
	writeResponse(response, handleMethod(C.GoString(method), requestBytes))
	return 0
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, length C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
	_ = length
}

//export cliproxyPluginShutdown
func cliproxyPluginShutdown() {}

func writeResponse(response *C.cliproxy_buffer, raw []byte) {
	if response == nil || len(raw) == 0 {
		return
	}
	ptr := C.CBytes(raw)
	if ptr == nil {
		return
	}
	response.ptr = ptr
	response.len = C.size_t(len(raw))
}
