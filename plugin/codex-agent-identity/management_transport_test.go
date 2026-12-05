package main

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginabi"
)

// cpaEscapeManagementResponseBody reproduces the stock CPA v7.2.152
// authenticated management boundary: pluginhost.escapeManagementResponseBody
// calls htmlsanitize.JSONBodyIfLikely. Resource routes do not. This test double
// stays in this repository and does not call CPA, Keeper, or any upstream.
func cpaEscapeManagementResponseBody(body []byte, contentType string) []byte {
	escaped, ok := cpaJSONBodyIfLikely(body, contentType)
	if !ok {
		return body
	}
	return escaped
}

func cpaJSONBodyIfLikely(body []byte, contentType string) ([]byte, bool) {
	if cpaIsJSONContentType(contentType) || cpaLooksLikeJSON(body) {
		return cpaJSONBody(body)
	}
	return body, false
}

func cpaJSONBody(body []byte) ([]byte, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return body, false
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return body, false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return body, false
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(cpaJSONValue(value)); err != nil {
		return body, false
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), true
}

func cpaJSONValue(value any) any {
	switch typed := value.(type) {
	case string:
		return html.EscapeString(typed)
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = cpaJSONValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = cpaJSONValue(item)
		}
		return out
	default:
		return value
	}
}

func cpaIsJSONContentType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(contentType))
	if err != nil {
		mediaType = strings.TrimSpace(contentType)
	}
	mediaType = strings.ToLower(mediaType)
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func cpaLooksLikeJSON(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[')
}

func TestManagementAPICallPreservesJSONAcrossCPASanitizer(t *testing.T) {
	const upstreamBody = `{"credits":null,"available_count":3,"applicable_available_count":0,"note":"a & b 中文","literal_entity":"say &#34;hi&#34;"}`
	wrapper := map[string]any{
		"status_code": http.StatusOK,
		"header":      map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
		"body":        upstreamBody,
	}
	rawWrapper, err := json.Marshal(wrapper)
	if err != nil {
		t.Fatal(err)
	}

	var received struct {
		method        string
		path          string
		authorization string
		cookie        string
		body          []byte
	}
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.method = r.Method
		received.path = r.URL.Path
		received.authorization = r.Header.Get("Authorization")
		received.cookie = r.Header.Get("Cookie")
		received.body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Sidecar-Route", "management-api-call")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawWrapper)
	}))
	defer sidecar.Close()

	directRequest, err := http.NewRequest(http.MethodPost, sidecar.URL+"/v0/management/api-call", bytes.NewReader([]byte(`{"auth_index":"native-oauth"}`)))
	if err != nil {
		t.Fatal(err)
	}
	directResponse, err := sidecar.Client().Do(directRequest)
	if err != nil {
		t.Fatal(err)
	}
	defer directResponse.Body.Close()
	directBody, _ := io.ReadAll(directResponse.Body)

	configurePluginForTest(t, "sidecar_api_url: "+sidecar.URL)
	requestBody := []byte(`{"auth_index":"native-oauth","method":"GET","url":"https://chatgpt.com/backend-api/wham/usage","header":{"Authorization":"Bearer $TOKEN$"}}`)
	payload, err := json.Marshal(managementRequest{
		Method: http.MethodPost,
		Path:   managementAPICallFullPath,
		Headers: http.Header{
			"Authorization": []string{"Bearer management-key"},
			"Cookie":        []string{"must-not-forward"},
		},
		Body: requestBody,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := handleMethod(pluginabi.MethodManagementHandle, payload)
	if err != nil {
		t.Fatal(err)
	}
	var pluginResponse managementResponse
	decodePluginResult(t, raw, &pluginResponse)
	if pluginResponse.StatusCode != http.StatusOK {
		t.Fatalf("plugin status=%d", pluginResponse.StatusCode)
	}
	if pluginResponse.Headers.Get("Content-Type") != "application/json" || pluginResponse.Headers.Get("X-Sidecar-Route") != "management-api-call" {
		t.Fatalf("plugin headers=%v", pluginResponse.Headers)
	}
	if received.method != http.MethodPost || received.path != sidecarAPICallPath || received.authorization != "Bearer management-key" || received.cookie != "" || string(received.body) != string(requestBody) {
		t.Fatalf("native forwarding changed: method=%s path=%s authorization=%q cookie=%q body=%s", received.method, received.path, received.authorization, received.cookie, received.body)
	}

	unprotected := cpaEscapeManagementResponseBody(directBody, directResponse.Header.Get("Content-Type"))
	var escaped struct {
		StatusCode int    `json:"status_code"`
		Body       string `json:"body"`
	}
	if json.Unmarshal(unprotected, &escaped) != nil || escaped.StatusCode != http.StatusOK {
		t.Fatalf("sanitized direct wrapper did not stay JSON: %s", unprotected)
	}
	if json.Valid([]byte(escaped.Body)) {
		t.Fatalf("unprotected CPA management route unexpectedly kept valid JSON: %s", escaped.Body)
	}
	if !strings.Contains(escaped.Body, "&#34;") {
		t.Fatalf("unprotected route did not show the observed &#34; discrepancy: %s", escaped.Body)
	}

	protected := cpaEscapeManagementResponseBody(pluginResponse.Body, pluginResponse.Headers.Get("Content-Type"))
	if !bytes.Equal(protected, pluginResponse.Body) {
		t.Fatalf("CPA sanitizer rewrote the protected plugin body:\n got %s\nwant %s", protected, pluginResponse.Body)
	}
	decodedPlugin := decodePluginManagementJSON(protected)
	if bytes.Contains(decodedPlugin, []byte(uiBridgeBodyPrefix)) {
		t.Fatalf("prefix remained after decode: %s", decodedPlugin)
	}
	assertEquivalentQuotaWrapper(t, directBody, decodedPlugin)
	if bytes.Contains(decodedPlugin, []byte("&#34;credits")) || strings.Contains(string(decodedPlugin), `say "hi"`) {
		t.Fatalf("decoder HTML-unescaped user data: %s", decodedPlugin)
	}

	resourcePayload, err := json.Marshal(managementRequest{Method: http.MethodGet, Path: resourceOpenFullPath})
	if err != nil {
		t.Fatal(err)
	}
	resourceRaw, err := handleMethod(pluginabi.MethodManagementHandle, resourcePayload)
	if err != nil {
		t.Fatal(err)
	}
	var resourceResponse managementResponse
	decodePluginResult(t, resourceRaw, &resourceResponse)
	if bytes.HasPrefix(resourceResponse.Body, []byte(uiBridgeBodyPrefix)) || resourceResponse.Headers.Get("Content-Type") == "" {
		t.Fatalf("resource route was adapted: status=%d type=%s", resourceResponse.StatusCode, resourceResponse.Headers.Get("Content-Type"))
	}
}

func assertEquivalentQuotaWrapper(t *testing.T, direct, plugin []byte) {
	t.Helper()
	type wrapped struct {
		StatusCode int                 `json:"status_code"`
		Header     map[string][]string `json:"header"`
		Body       string              `json:"body"`
	}
	var left, right wrapped
	if err := json.Unmarshal(direct, &left); err != nil {
		t.Fatalf("direct wrapper: %v", err)
	}
	if err := json.Unmarshal(plugin, &right); err != nil {
		t.Fatalf("plugin wrapper: %v", err)
	}
	if left.StatusCode != right.StatusCode || left.StatusCode != http.StatusOK {
		t.Fatalf("status direct=%d plugin=%d", left.StatusCode, right.StatusCode)
	}
	if !json.Valid([]byte(left.Body)) || !json.Valid([]byte(right.Body)) {
		t.Fatalf("wrapper body is not JSON\ndirect %s\nplugin %s", left.Body, right.Body)
	}
	var directValue, pluginValue any
	if json.Unmarshal([]byte(left.Body), &directValue) != nil || json.Unmarshal([]byte(right.Body), &pluginValue) != nil {
		t.Fatalf("semantic decode failed\ndirect %s\nplugin %s", left.Body, right.Body)
	}
	directCanonical, _ := json.Marshal(directValue)
	pluginCanonical, _ := json.Marshal(pluginValue)
	if !bytes.Equal(directCanonical, pluginCanonical) {
		t.Fatalf("routes differ\ndirect %s\nplugin %s", directCanonical, pluginCanonical)
	}
	payload, ok := directValue.(map[string]any)
	if !ok {
		t.Fatalf("quota payload = %#v", directValue)
	}
	if payload["note"] != "a & b 中文" || payload["literal_entity"] != `say &#34;hi&#34;` || payload["credits"] != nil {
		t.Fatalf("quotes, ampersand, non-ASCII, or literal entity changed: %#v", payload)
	}
	if payload["available_count"] != float64(3) || payload["applicable_available_count"] != float64(0) {
		t.Fatalf("counts changed: %#v", payload)
	}
}

func TestQuotaConsumerRejectsStatusWithoutJSONContent(t *testing.T) {
	valid := `{"credits":null,"available_count":3,"applicable_available_count":0}`
	if _, err := acceptQuotaContent(http.StatusOK, valid); err != nil {
		t.Fatal(err)
	}
	escaped := strings.ReplaceAll(valid, `"`, `&#34;`)
	if _, err := acceptQuotaContent(http.StatusOK, escaped); err == nil {
		t.Fatal("status 200 with HTML-escaped JSON was accepted")
	}
	if _, err := acceptQuotaContent(http.StatusUnauthorized, `{"error":"rejected_by_access_enforcement"}`); err == nil {
		t.Fatal("non-success status was accepted as quota content")
	}
}

func acceptQuotaContent(status int, body string) (json.RawMessage, error) {
	if status < 200 || status >= 300 {
		return nil, errQuotaStatus
	}
	if !json.Valid([]byte(body)) {
		return nil, errQuotaContent
	}
	return json.RawMessage(body), nil
}

var (
	errQuotaStatus  = errString("quota response status is not success")
	errQuotaContent = errString("quota response content is not valid JSON")
)

type errString string

func (e errString) Error() string { return string(e) }
