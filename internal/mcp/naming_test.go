package mcp

import "testing"

func TestFormatAndParseMCPToolName(t *testing.T) {
	cases := []struct {
		server string
		raw    string
		want   string
	}{
		{server: "photos", raw: "search", want: "mcp__photos__search"},
		{server: "filesystem", raw: "read_file", want: "mcp__filesystem__read_file"},
		{server: "photos", raw: "search.photo", want: "mcp__photos__search_photo"},
		{server: "a_b", raw: "tool__x", want: "mcp__a_b__tool__x"},
	}
	for _, tc := range cases {
		got := FormatMCPToolName(tc.server, tc.raw)
		if got != tc.want {
			t.Errorf("FormatMCPToolName(%q, %q) = %q, want %q", tc.server, tc.raw, got, tc.want)
			continue
		}
		server, raw, ok := ParseMCPToolName(got)
		if !ok {
			t.Errorf("ParseMCPToolName(%q) failed", got)
			continue
		}
		if server != tc.server || raw != sanitizeSegment(tc.raw) {
			t.Errorf("ParseMCPToolName(%q) = (%q, %q), want (%q, %q)", got, server, raw, tc.server, sanitizeSegment(tc.raw))
		}
	}
}

func TestParseMCPToolNameRejectsInvalid(t *testing.T) {
	for _, name := range []string{"", "photos_search", "mcp__", "mcp____x", "mcp__photos__", "other__photos__search"} {
		if server, raw, ok := ParseMCPToolName(name); ok {
			t.Errorf("ParseMCPToolName(%q) = (%q, %q, true), want false", name, server, raw)
		}
	}
}
