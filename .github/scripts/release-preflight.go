package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/simplez2/cpa-codex-agent-identity/internal/releaseimmutability"
)

func main() {
	repository := flag.String("repository", os.Getenv("GITHUB_REPOSITORY"), "owner/name")
	tag := flag.String("tag", os.Getenv("GITHUB_REF_NAME"), "release tag, including the v prefix")
	githubOutput := flag.String("github-output", "", "optional GitHub Actions output file")
	githubAPI := flag.String("github-api", "https://api.github.com", "GitHub API root")
	registry := flag.String("registry", "https://ghcr.io", "GHCR registry root")
	flag.Parse()

	report, err := (releaseimmutability.Client{
		GitHubAPI:  *githubAPI,
		Registry:   *registry,
		Token:      strings.TrimSpace(os.Getenv("GH_TOKEN")),
		Repository: strings.TrimSpace(*repository),
		Tag:        strings.TrimSpace(*tag),
	}).Inspect(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "release-preflight:", err)
		os.Exit(1)
	}
	decision := releaseimmutability.Decide(report)
	fmt.Printf("release-preflight: %s (%s)\n", decision.Action, decision.Reason)
	fmt.Printf("release=%s image=%s digest=%s\n", report.ReleaseState, report.ImageState, report.ImageDigest)
	if *githubOutput != "" {
		if err := appendGitHubOutput(*githubOutput, map[string]string{
			"decision":      decision.Action,
			"release_state": report.ReleaseState,
			"image_state":   report.ImageState,
			"image_digest":  report.ImageDigest,
			"reason":        decision.Reason,
		}); err != nil {
			fmt.Fprintln(os.Stderr, "release-preflight:", err)
			os.Exit(1)
		}
	}
	if decision.Action == releaseimmutability.DecisionFailClosed {
		os.Exit(1)
	}
}

func appendGitHubOutput(path string, values map[string]string) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	for _, key := range []string{"decision", "release_state", "image_state", "image_digest", "reason"} {
		if strings.ContainsAny(values[key], "\r\n") {
			return fmt.Errorf("output %s contains a newline", key)
		}
		if _, err := fmt.Fprintf(file, "%s=%s\n", key, values[key]); err != nil {
			return err
		}
	}
	return nil
}
