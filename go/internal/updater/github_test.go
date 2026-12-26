package updater

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(status int, body string, header ...string) *http.Response {
	h := http.Header{}
	for i := 0; i+1 < len(header); i += 2 {
		h.Set(header[i], header[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}
}

// fakeGitHub answers by URL and records which URLs were asked for and with
// what Authorization. Nothing leaves the machine.
func fakeGitHub(token string, routes map[string]func() *http.Response) (*GitHubReleaseClient, *[]string) {
	seen := []string{}
	client := newGitHubReleaseClient("https://api.github.com/latest", token)
	client.http.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r.URL.String()+" "+r.Header.Get("Authorization"))
		if route, ok := routes[r.URL.String()]; ok {
			response := route()
			response.Request = r
			return response, nil
		}
		return nil, errors.New("connection refused")
	})
	return client, &seen
}

func redirect(to string) func() *http.Response {
	return func() *http.Response { return reply(302, "", "Location", to) }
}

func body(text string) func() *http.Response {
	return func() *http.Response { return reply(200, text) }
}

func TestTokenGoesOnlyToGitHubItself(t *testing.T) {
	cdn := "https://release-assets.githubusercontent.com/asset"
	client, seen := fakeGitHub("secret", map[string]func() *http.Response{
		"https://api.github.com/latest":          body(`{"ok":true}`),
		"https://github.com/o/r/releases/a":      redirect(cdn),
		cdn:                                      body("binary"),
		"https://example.com/a":                  body("x"),
		"https://github.com.evil.example/a":      body("x"),
		"http://api.github.com/a":                body("x"),
		"https://objects.githubusercontent.com/": body("x"),
	})
	ctx := context.Background()
	if text, err := client.FetchLatest(ctx); err != nil || text != `{"ok":true}` {
		t.Fatalf("latest: %q %v", text, err)
	}
	dest := filepath.Join(t.TempDir(), "sub", "asset")
	if err := client.Download(ctx, "https://github.com/o/r/releases/a", dest); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(dest); string(raw) != "binary" {
		t.Fatalf("downloaded %q", raw)
	}
	for _, url := range []string{"https://example.com/a", "https://github.com.evil.example/a", "http://api.github.com/a", "https://objects.githubusercontent.com/"} {
		_ = client.Download(ctx, url, filepath.Join(t.TempDir(), "x"))
	}
	for _, line := range *seen {
		url, auth, _ := strings.Cut(line, " ")
		ours := url == "https://api.github.com/latest" || strings.HasPrefix(url, "https://github.com/")
		if ours && auth != "Bearer secret" {
			t.Errorf("%s: no token", url)
		}
		if !ours && auth != "" {
			t.Errorf("%s received the token", url)
		}
	}
}

func TestRedirectsStayOnReleaseHosts(t *testing.T) {
	for _, target := range []string{
		"https://evil.example/asset",
		"https://github.com.evil.example/asset",
		"http://github.com/asset",
		"https://github.com:8443/asset",
	} {
		client, seen := fakeGitHub("secret", map[string]func() *http.Response{
			"https://github.com/a": redirect(target),
			target:                 body("stolen"),
		})
		dest := filepath.Join(t.TempDir(), "asset")
		err := client.Download(context.Background(), "https://github.com/a", dest)
		if err == nil || !strings.Contains(err.Error(), "refusing redirect") {
			t.Errorf("%s: %v", target, err)
		}
		if len(*seen) != 1 {
			t.Errorf("%s: the redirect was followed: %v", target, *seen)
		}
		if _, err := os.Stat(dest); err == nil {
			t.Errorf("%s: a file was written", target)
		}
	}
	client, seen := fakeGitHub("", map[string]func() *http.Response{
		"https://github.com/loop": redirect("https://github.com/loop"),
	})
	if err := client.Download(context.Background(), "https://github.com/loop", filepath.Join(t.TempDir(), "x")); err == nil {
		t.Fatal("an endless redirect succeeded")
	}
	if len(*seen) > 12 {
		t.Fatalf("followed %d redirects", len(*seen))
	}
}

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, errors.New("connection reset") }
func (brokenBody) Close() error             { return nil }

func TestGitHubFailuresAreErrors(t *testing.T) {
	broken := func() *http.Response {
		return &http.Response{StatusCode: 200, Body: brokenBody{}, Header: http.Header{}}
	}
	client, _ := fakeGitHub("", map[string]func() *http.Response{
		"https://api.github.com/latest": func() *http.Response { return reply(403, "rate limited") },
		"https://github.com/missing":    func() *http.Response { return reply(404, "") },
		"https://github.com/cut":        broken,
		"https://github.com/ok":         body("x"),
	})
	ctx := context.Background()
	var fetch *FetchError
	if _, err := client.FetchLatest(ctx); !errors.As(err, &fetch) || fetch.Status != 403 {
		t.Fatalf("latest: %v", err)
	}
	dir := t.TempDir()
	for _, url := range []string{"https://github.com/missing", "https://github.com/offline", "https://github.com/cut", "://bad"} {
		if err := client.Download(ctx, url, filepath.Join(dir, "asset")); err == nil {
			t.Errorf("%s: no error", url)
		}
	}
	// The destination cannot be made: its parent is a file.
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dest := range []string{filepath.Join(blocker, "asset"), dir} {
		if err := client.Download(ctx, "https://github.com/ok", dest); err == nil {
			t.Errorf("%s: no error", dest)
		}
	}
	client.latestURL = "https://api.github.com/broken"
	if _, err := client.FetchLatest(ctx); err == nil {
		t.Fatal("offline: no error")
	}
}

func TestGitHubTokenSources(t *testing.T) {
	fake := t.TempDir()
	gh := filepath.Join(fake, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\necho from-gh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fake)
	t.Setenv("GITHUB_TOKEN", "  ")
	t.Setenv("GH_TOKEN", "")
	if got := githubToken(); got != "from-gh" {
		t.Fatalf("gh: %q", got)
	}
	t.Setenv("GH_TOKEN", "second")
	if got := githubToken(); got != "second" {
		t.Fatalf("GH_TOKEN: %q", got)
	}
	t.Setenv("GITHUB_TOKEN", "first")
	if got := githubToken(); got != "first" {
		t.Fatalf("GITHUB_TOKEN: %q", got)
	}
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("PATH", t.TempDir())
	if got := githubToken(); got != "" {
		t.Fatalf("no gh: %q", got)
	}
}
