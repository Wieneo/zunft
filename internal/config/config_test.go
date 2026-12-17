package config

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

func TestWithFiles(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := withFiles([]string{"ZUNFT_OIDC_CLIENT_SECRET_FILE=" + secret, "OTHER_FILE=/nope"})
	if err != nil {
		t.Fatal(err)
	}
	if got["ZUNFT_OIDC_CLIENT_SECRET"] != "s3cret" {
		t.Errorf("secret from file = %q, want %q", got["ZUNFT_OIDC_CLIENT_SECRET"], "s3cret")
	}
	if _, ok := got["OTHER"]; ok {
		t.Error("variables without the ZUNFT_ prefix must not be read from files")
	}

	if _, err := withFiles([]string{"ZUNFT_X=1", "ZUNFT_X_FILE=" + secret}); err == nil {
		t.Error("setting both ZUNFT_X and ZUNFT_X_FILE must be an error")
	}
}

func TestLoad(t *testing.T) {
	t.Setenv("ZUNFT_BASE_URL", "https://zunft.example.com/")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BaseURL != "https://zunft.example.com" {
		t.Errorf("BaseURL = %q, trailing slash should be trimmed", cfg.BaseURL)
	}
	if !*cfg.CookieSecure {
		t.Error("cookies must be secure behind https")
	}
	if err := cfg.RequireOIDC(); err == nil {
		t.Error("RequireOIDC must fail without issuer and client ID")
	}
	if err := cfg.RequireMem0(); err == nil {
		t.Error("RequireMem0 must fail without a token")
	}
	t.Setenv("ZUNFT_MEM0_TOKEN", "t")
	if cfg, _ := Load(); cfg.RequireMem0() != nil {
		t.Error("RequireMem0 must pass with a token")
	}

	t.Setenv("ZUNFT_MEM0_URL", "zunft-mem0:8000")
	if _, err := Load(); err == nil {
		t.Error("a Mem0 URL without scheme must be rejected")
	}
	t.Setenv("ZUNFT_MEM0_URL", "http://zunft-mem0:8000")

	t.Setenv("ZUNFT_BASE_URL", "not a url")
	if _, err := Load(); err == nil {
		t.Error("an invalid base URL must be rejected")
	}
}

// ZUNFT_MEMORY_MIN_SCORE gates memory search by relevance (D131): its default and its 0..1
// bounds are part of the contract.
func TestMemoryMinScore(t *testing.T) {
	cfg, err := Load()
	if err != nil || cfg.MemoryMinScore != 0.4 {
		t.Fatalf("unset = %v, %v; want the calibrated default 0.4", cfg.MemoryMinScore, err)
	}
	for _, want := range []float64{0, 0.7, 1} {
		t.Setenv("ZUNFT_MEMORY_MIN_SCORE", strconv.FormatFloat(want, 'f', -1, 64))
		if cfg, err := Load(); err != nil || cfg.MemoryMinScore != want {
			t.Errorf("%v = %v, %v", want, cfg.MemoryMinScore, err)
		}
	}
	for _, bad := range []string{"-0.1", "1.5", "not-a-number"} {
		t.Setenv("ZUNFT_MEMORY_MIN_SCORE", bad)
		if _, err := Load(); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func TestDependencyCommandList(t *testing.T) {
	if got := (Config{}).DependencyCommandList(); !slices.Equal(got, DefaultDependencyCommands) {
		t.Errorf("unset = %q, want the defaults", got)
	}
	if got := (Config{DependencyCommands: " none\n"}).DependencyCommandList(); len(got) != 0 {
		t.Errorf("none = %q", got)
	}
	got := Config{DependencyCommands: "go mod download\n\n# Rust\n  cargo fetch \ngo mod download\n"}.DependencyCommandList()
	if want := []string{"go mod download", "cargo fetch"}; !slices.Equal(got, want) {
		t.Errorf("a list = %q, want %q", got, want)
	}
}

// A person opens the pull requests for Zunft's changes unless the App is told to (D124).
func TestGitHubPullAuthor(t *testing.T) {
	cfg, err := Load()
	if err != nil || cfg.GitHubPullAuthor != "person" {
		t.Fatalf("unset = %q, %v; want person", cfg.GitHubPullAuthor, err)
	}
	t.Setenv("ZUNFT_GITHUB_PULL_AUTHOR", "app")
	if cfg, err := Load(); err != nil || cfg.GitHubPullAuthor != "app" {
		t.Errorf("app = %q, %v", cfg.GitHubPullAuthor, err)
	}
	t.Setenv("ZUNFT_GITHUB_PULL_AUTHOR", "bot")
	if _, err := Load(); err == nil {
		t.Error("a value other than person or app must be rejected")
	}
}
