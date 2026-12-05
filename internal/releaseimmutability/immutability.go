// Package releaseimmutability decides whether a tag workflow may publish a
// GitHub Release or a versioned GHCR image. Lookups are read-only. A verified
// 404 is the only missing result; authorization and network failures stay
// unknown and fail closed.
package releaseimmutability

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	StateMissing = "missing"
	StatePresent = "present"
	StateUnknown = "unknown"

	DecisionPublish      = "publish"
	DecisionReuseImage   = "reuse-image"
	DecisionReuseRelease = "reuse-release"
	DecisionReuseAll     = "reuse-all"
	DecisionFailClosed   = "fail-closed"
)

// Report is the verified state of the two immutable publication targets.
type Report struct {
	ReleaseState string
	ImageState   string
	ImageDigest  string
	ReleaseError string
	ImageError   string
	// ReleaseVerified is true when an existing release has checksums and both
	// archive families. An incomplete release cannot be silently recreated.
	ReleaseVerified bool
}

// Decision is the publishing action allowed by Report.
type Decision struct {
	Action string
	Reason string
}

// Decide fails closed unless each target is a verified missing or present asset.
// An existing versioned image is never a candidate for rebuild. An existing
// release is never a candidate for gh release create. The mutable latest alias
// is not part of this decision.
func Decide(report Report) Decision {
	if report.ReleaseState == StateUnknown || report.ImageState == StateUnknown ||
		report.ReleaseState == "" || report.ImageState == "" {
		return Decision{Action: DecisionFailClosed, Reason: unknownReason(report)}
	}
	if report.ReleaseState == StatePresent && !report.ReleaseVerified {
		return Decision{Action: DecisionFailClosed, Reason: "existing GitHub Release is missing immutable assets"}
	}
	if report.ImageState == StatePresent && !validDigest(report.ImageDigest) {
		return Decision{Action: DecisionFailClosed, Reason: "existing GHCR image has no digest"}
	}
	switch {
	case report.ReleaseState == StateMissing && report.ImageState == StateMissing:
		return Decision{Action: DecisionPublish, Reason: "versioned GitHub Release and GHCR image are both absent"}
	case report.ReleaseState == StateMissing && report.ImageState == StatePresent:
		return Decision{Action: DecisionReuseImage, Reason: "reuse the existing GHCR image; publish only the missing GitHub Release"}
	case report.ReleaseState == StatePresent && report.ImageState == StateMissing:
		return Decision{Action: DecisionReuseRelease, Reason: "reuse the existing GitHub Release; publish only the missing GHCR image"}
	case report.ReleaseState == StatePresent && report.ImageState == StatePresent:
		return Decision{Action: DecisionReuseAll, Reason: "reuse the existing GitHub Release and GHCR image"}
	default:
		return Decision{Action: DecisionFailClosed, Reason: "unrecognized release lookup state"}
	}
}

func unknownReason(report Report) string {
	parts := make([]string, 0, 2)
	if report.ReleaseState != StateMissing && report.ReleaseState != StatePresent {
		if report.ReleaseError != "" {
			parts = append(parts, "GitHub Release lookup: "+report.ReleaseError)
		} else {
			parts = append(parts, "GitHub Release lookup failed")
		}
	}
	if report.ImageState != StateMissing && report.ImageState != StatePresent {
		if report.ImageError != "" {
			parts = append(parts, "GHCR image lookup: "+report.ImageError)
		} else {
			parts = append(parts, "GHCR image lookup failed")
		}
	}
	if len(parts) == 0 {
		return "release lookup failed closed"
	}
	return strings.Join(parts, "; ")
}

func validDigest(digest string) bool {
	rest, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(rest) != 64 {
		return false
	}
	for _, char := range rest {
		switch {
		case char >= '0' && char <= '9', char >= 'a' && char <= 'f':
		default:
			return false
		}
	}
	return true
}

// Client performs read-only GitHub and GHCR lookups.
type Client struct {
	HTTP       *http.Client
	GitHubAPI  string
	Registry   string
	Token      string
	Repository string
	Tag        string
}

// Inspect queries the GitHub Release and the versioned GHCR manifest.
// It does not create, upload, delete, or push anything.
func (c Client) Inspect(ctx context.Context) (Report, error) {
	repository := strings.TrimSpace(c.Repository)
	tag := strings.TrimSpace(c.Tag)
	if !strings.Contains(repository, "/") || strings.Contains(repository, " ") {
		return Report{}, errors.New("repository must be owner/name")
	}
	if !strings.HasPrefix(tag, "v") || strings.ContainsAny(tag, " /") {
		return Report{}, errors.New("tag must be a version tag")
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second, CheckRedirect: refuseRedirect}
	}
	githubAPI := strings.TrimRight(strings.TrimSpace(c.GitHubAPI), "/")
	if githubAPI == "" {
		githubAPI = "https://api.github.com"
	}
	registry := strings.TrimRight(strings.TrimSpace(c.Registry), "/")
	if registry == "" {
		registry = "https://ghcr.io"
	}
	report := Report{}
	releaseState, verified, releaseErr := c.lookupRelease(ctx, httpClient, githubAPI, repository, tag)
	report.ReleaseState = releaseState
	report.ReleaseVerified = verified
	if releaseErr != nil {
		report.ReleaseError = releaseErr.Error()
	}
	imageState, digest, imageErr := c.lookupImage(ctx, httpClient, registry, repository, tag)
	report.ImageState = imageState
	report.ImageDigest = digest
	if imageErr != nil {
		report.ImageError = imageErr.Error()
	}
	return report, nil
}

func refuseRedirect(*http.Request, []*http.Request) error {
	return errors.New("redirect")
}

func (c Client) lookupRelease(ctx context.Context, httpClient *http.Client, githubAPI, repository, tag string) (string, bool, error) {
	endpoint := githubAPI + "/repos/" + repository + "/releases/tags/" + url.PathEscape(tag)
	status, body, err := c.get(ctx, httpClient, endpoint, "", "application/vnd.github+json")
	if err != nil {
		return StateUnknown, false, fmt.Errorf("network: %w", err)
	}
	switch status {
	case http.StatusNotFound:
		return StateMissing, false, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return StateUnknown, false, fmt.Errorf("authorization: HTTP %d", status)
	case http.StatusOK:
		verified, err := releaseHasImmutableAssets(body, tag)
		if err != nil {
			return StateUnknown, false, err
		}
		return StatePresent, verified, nil
	default:
		return StateUnknown, false, fmt.Errorf("network: HTTP %d", status)
	}
}

func releaseHasImmutableAssets(body []byte, tag string) (bool, error) {
	version := strings.TrimPrefix(strings.TrimSpace(tag), "v")
	if version == "" || version == tag {
		return false, errors.New("network: release tag has no version")
	}
	var release struct {
		Assets []struct {
			Name string `json:"name"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return false, fmt.Errorf("network: invalid release response")
	}
	required := []string{
		"checksums.txt",
		fmt.Sprintf("codex-agent-identity_%s_linux_amd64.zip", version),
		fmt.Sprintf("codex-agent-identity_%s_linux_arm64.zip", version),
		fmt.Sprintf("cpa-codex-agent-identity-sidecar_%s_linux_amd64.tar.gz", version),
		fmt.Sprintf("cpa-codex-agent-identity-sidecar_%s_linux_arm64.tar.gz", version),
	}
	present := make(map[string]bool, len(release.Assets))
	for _, asset := range release.Assets {
		present[asset.Name] = true
	}
	for _, name := range required {
		if !present[name] {
			return false, nil
		}
	}
	return true, nil
}

func (c Client) lookupImage(ctx context.Context, httpClient *http.Client, registry, repository, tag string) (string, string, error) {
	image := strings.ToLower(repository)
	token, err := c.registryToken(ctx, httpClient, registry, image)
	if err != nil {
		return StateUnknown, "", err
	}
	endpoint := registry + "/v2/" + image + "/manifests/" + url.PathEscape(tag)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return StateUnknown, "", fmt.Errorf("network: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", "))
	response, err := httpClient.Do(request)
	if err != nil {
		return StateUnknown, "", fmt.Errorf("network: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	switch response.StatusCode {
	case http.StatusNotFound:
		return StateMissing, "", nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return StateUnknown, "", fmt.Errorf("authorization: HTTP %d", response.StatusCode)
	case http.StatusOK:
		digest := strings.TrimSpace(response.Header.Get("Docker-Content-Digest"))
		if !validDigest(digest) {
			return StateUnknown, "", errors.New("network: manifest response has no digest")
		}
		return StatePresent, digest, nil
	default:
		return StateUnknown, "", fmt.Errorf("network: HTTP %d", response.StatusCode)
	}
}

func (c Client) registryToken(ctx context.Context, httpClient *http.Client, registry, image string) (string, error) {
	endpoint := registry + "/token?service=ghcr.io&scope=" + url.QueryEscape("repository:"+image+":pull")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("network: %w", err)
	}
	if token := strings.TrimSpace(c.Token); token != "" {
		// GHCR's token service expects the GitHub token as an HTTP Basic
		// password. A Bearer credential on this exchange is rejected.
		request.SetBasicAuth("token", token)
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("network: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("network: %w", err)
	}
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "", fmt.Errorf("authorization: registry token HTTP %d", response.StatusCode)
	case http.StatusOK:
		var token struct {
			Token string `json:"token"`
		}
		if json.Unmarshal(body, &token) != nil || strings.TrimSpace(token.Token) == "" {
			return "", errors.New("authorization: registry token response was empty")
		}
		return token.Token, nil
	default:
		return "", fmt.Errorf("network: registry token HTTP %d", response.StatusCode)
	}
}

func (c Client) get(ctx context.Context, httpClient *http.Client, endpoint, authorization, accept string) (int, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, nil, err
	}
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	} else if strings.TrimSpace(c.Token) != "" {
		request.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if accept != "" {
		request.Header.Set("Accept", accept)
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return response.StatusCode, nil, err
	}
	return response.StatusCode, body, nil
}
