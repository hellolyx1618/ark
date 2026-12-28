package mcp

import (
	"slices"
	"testing"
)

func TestResolveSpecExpandsEnvironment(t *testing.T) {
	t.Setenv("ARK_TEST_BIN", "/opt/mcp/server")
	t.Setenv("ARK_TEST_TOKEN", "secret-token")
	t.Setenv("ARK_TEST_HOST", "mcp.example.com")
	spec := ServerSpec{
		Transport: "stdio",
		Command:   "${env:ARK_TEST_BIN}",
		Args:      []string{"--token", "${env:ARK_TEST_TOKEN}"},
		Env:       map[string]string{"API_KEY": "${env:ARK_TEST_TOKEN}"},
		URL:       "https://${env:ARK_TEST_HOST}/mcp",
		Headers:   map[string]string{"Authorization": "Bearer ${env:ARK_TEST_TOKEN}"},
	}
	got := resolveSpec(spec)
	if got.Command != "/opt/mcp/server" {
		t.Fatalf("command = %q", got.Command)
	}
	if !slices.Equal(got.Args, []string{"--token", "secret-token"}) {
		t.Fatalf("args = %#v", got.Args)
	}
	if got.Env["API_KEY"] != "secret-token" {
		t.Fatalf("env = %#v", got.Env)
	}
	if got.URL != "https://mcp.example.com/mcp" {
		t.Fatalf("url = %q", got.URL)
	}
	if got.Headers["Authorization"] != "Bearer secret-token" {
		t.Fatalf("headers = %#v", got.Headers)
	}
}

func TestResolveSpecMissingEnvironmentBecomesEmpty(t *testing.T) {
	t.Setenv("ARK_TEST_MISSING", "")
	spec := ServerSpec{Transport: "http", URL: "https://example.com/${env:ARK_TEST_MISSING}"}
	if got := resolveSpec(spec).URL; got != "https://example.com/" {
		t.Fatalf("url = %q", got)
	}
}
