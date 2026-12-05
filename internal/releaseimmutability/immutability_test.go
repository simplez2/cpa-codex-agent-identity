package releaseimmutability

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecidePublishingMatrix(t *testing.T) {
	t.Parallel()
	digest := "sha256:" + strings.Repeat("ab", 32)
	tests := []struct {
		name   string
		report Report
		action string
	}{
		{name: "fresh", report: Report{ReleaseState: StateMissing, ImageState: StateMissing}, action: DecisionPublish},
		{name: "image only", report: Report{ReleaseState: StateMissing, ImageState: StatePresent, ImageDigest: digest}, action: DecisionReuseImage},
		{name: "release only", report: Report{ReleaseState: StatePresent, ReleaseVerified: true, ImageState: StateMissing}, action: DecisionReuseRelease},
		{name: "both present", report: Report{ReleaseState: StatePresent, ReleaseVerified: true, ImageState: StatePresent, ImageDigest: digest}, action: DecisionReuseAll},
		{name: "release auth", report: Report{ReleaseState: StateUnknown, ReleaseError: "authorization: HTTP 401", ImageState: StateMissing}, action: DecisionFailClosed},
		{name: "image network", report: Report{ReleaseState: StateMissing, ImageState: StateUnknown, ImageError: "network: connection refused"}, action: DecisionFailClosed},
		{name: "incomplete release", report: Report{ReleaseState: StatePresent, ImageState: StateMissing}, action: DecisionFailClosed},
		{name: "image without digest", report: Report{ReleaseState: StateMissing, ImageState: StatePresent}, action: DecisionFailClosed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decision := Decide(test.report)
			if decision.Action != test.action || decision.Reason == "" {
				t.Fatalf("decision=%+v want %s", decision, test.action)
			}
			if test.action == DecisionReuseAll || test.action == DecisionReuseImage {
				if strings.Contains(decision.Reason, "rebuild") {
					t.Fatal(decision.Reason)
				}
			}
		})
	}
}

func TestInspectMockedPublicationStates(t *testing.T) {
	t.Parallel()
	digest := "sha256:" + strings.Repeat("cd", 32)
	assets := versionedReleaseAssets("0.3.20")
	tests := []struct {
		name         string
		releaseCode  int
		releaseBody  any
		tokenCode    int
		manifestCode int
		digest       string
		action       string
		releaseState string
		imageState   string
	}{
		{
			name: "existing release", releaseCode: http.StatusOK, releaseBody: map[string]any{"assets": assets},
			tokenCode: http.StatusOK, manifestCode: http.StatusOK, digest: digest,
			action: DecisionReuseAll, releaseState: StatePresent, imageState: StatePresent,
		},
		{
			name: "existing image only", releaseCode: http.StatusNotFound, releaseBody: map[string]string{"message": "Not Found"},
			tokenCode: http.StatusOK, manifestCode: http.StatusOK, digest: digest,
			action: DecisionReuseImage, releaseState: StateMissing, imageState: StatePresent,
		},
		{
			name: "fresh version", releaseCode: http.StatusNotFound, releaseBody: map[string]string{"message": "Not Found"},
			tokenCode: http.StatusOK, manifestCode: http.StatusNotFound,
			action: DecisionPublish, releaseState: StateMissing, imageState: StateMissing,
		},
		{
			name: "release authorization failure", releaseCode: http.StatusUnauthorized, releaseBody: map[string]string{"message": "unauthorized"},
			tokenCode: http.StatusOK, manifestCode: http.StatusNotFound,
			action: DecisionFailClosed, releaseState: StateUnknown, imageState: StateMissing,
		},
		{
			name: "registry authorization failure", releaseCode: http.StatusNotFound, releaseBody: map[string]string{"message": "Not Found"},
			tokenCode: http.StatusForbidden, manifestCode: http.StatusOK, digest: digest,
			action: DecisionFailClosed, releaseState: StateMissing, imageState: StateUnknown,
		},
		{
			name: "manifest server error", releaseCode: http.StatusNotFound, releaseBody: map[string]string{"message": "Not Found"},
			tokenCode: http.StatusOK, manifestCode: http.StatusBadGateway,
			action: DecisionFailClosed, releaseState: StateMissing, imageState: StateUnknown,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var methods []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				methods = append(methods, r.Method+" "+r.URL.Path)
				if r.Method != http.MethodGet {
					http.Error(w, "write", http.StatusMethodNotAllowed)
					return
				}
				switch {
				case strings.Contains(r.URL.Path, "/releases/tags/"):
					w.WriteHeader(test.releaseCode)
					_ = json.NewEncoder(w).Encode(test.releaseBody)
				case r.URL.Path == "/token":
					user, password, ok := r.BasicAuth()
					if !ok || user == "" || password == "" || strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
						http.Error(w, "basic auth required", http.StatusUnauthorized)
						return
					}
					w.WriteHeader(test.tokenCode)
					if test.tokenCode == http.StatusOK {
						_ = json.NewEncoder(w).Encode(map[string]string{"token": "registry-token"})
					}
				case strings.Contains(r.URL.Path, "/manifests/"):
					if test.digest != "" {
						w.Header().Set("Docker-Content-Digest", test.digest)
					}
					w.WriteHeader(test.manifestCode)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			report, err := (Client{
				HTTP:       server.Client(),
				GitHubAPI:  server.URL,
				Registry:   server.URL,
				Token:      "github-token",
				Repository: "simplez2/cpa-codex-agent-identity",
				Tag:        "v0.3.20",
			}).Inspect(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			decision := Decide(report)
			if report.ReleaseState != test.releaseState || report.ImageState != test.imageState || decision.Action != test.action {
				t.Fatalf("report=%+v decision=%+v", report, decision)
			}
			if test.imageState == StatePresent && report.ImageDigest != test.digest {
				t.Fatalf("digest=%s", report.ImageDigest)
			}
			for _, method := range methods {
				if !strings.HasPrefix(method, "GET ") {
					t.Fatalf("lookup was not read-only: %s", method)
				}
			}
			if test.action == DecisionFailClosed && !strings.Contains(decision.Reason, "authorization") && !strings.Contains(decision.Reason, "network") && !strings.Contains(decision.Reason, "missing immutable") {
				t.Fatalf("failure was not classified: %s", decision.Reason)
			}
		})
	}
}

func TestInspectRejectsReleaseMissingAnArchitecture(t *testing.T) {
	t.Parallel()
	assets := versionedReleaseAssets("0.3.20")
	incomplete := assets[:len(assets)-1]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			user, password, ok := r.BasicAuth()
			if !ok || user == "" || password == "" {
				http.Error(w, "basic auth required", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "registry-token"})
			return
		}
		if strings.Contains(r.URL.Path, "/manifests/") {
			w.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("ab", 32))
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"assets": incomplete})
	}))
	defer server.Close()
	report, err := (Client{
		HTTP:       server.Client(),
		GitHubAPI:  server.URL,
		Registry:   server.URL,
		Token:      "github-token",
		Repository: "simplez2/cpa-codex-agent-identity",
		Tag:        "v0.3.20",
	}).Inspect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	decision := Decide(report)
	if report.ReleaseState != StatePresent || report.ReleaseVerified || decision.Action != DecisionFailClosed {
		t.Fatalf("report=%+v decision=%+v", report, decision)
	}
}

func versionedReleaseAssets(version string) []map[string]string {
	names := []string{
		"checksums.txt",
		"codex-agent-identity_" + version + "_linux_amd64.zip",
		"codex-agent-identity_" + version + "_linux_arm64.zip",
		"cpa-codex-agent-identity-sidecar_" + version + "_linux_amd64.tar.gz",
		"cpa-codex-agent-identity-sidecar_" + version + "_linux_arm64.tar.gz",
	}
	assets := make([]map[string]string, 0, len(names))
	for _, name := range names {
		assets = append(assets, map[string]string{"name": name})
	}
	return assets
}

func TestInspectNetworkFailureIsNotMissing(t *testing.T) {
	t.Parallel()
	report, err := (Client{
		HTTP:       &http.Client{Transport: roundTripError{}},
		GitHubAPI:  "https://github.example",
		Registry:   "https://ghcr.example",
		Repository: "simplez2/cpa-codex-agent-identity",
		Tag:        "v0.3.20",
	}).Inspect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	decision := Decide(report)
	if report.ReleaseState != StateUnknown || report.ImageState != StateUnknown || decision.Action != DecisionFailClosed {
		t.Fatalf("report=%+v decision=%+v", report, decision)
	}
	if !strings.Contains(report.ReleaseError, "network") || !strings.Contains(decision.Reason, "network") {
		t.Fatalf("network error was not distinguished: %+v %s", report, decision.Reason)
	}
}

type roundTripError struct{}

func (roundTripError) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial tcp: connection refused")
}
