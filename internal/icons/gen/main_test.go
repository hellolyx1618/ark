package main

import (
	"strings"
	"testing"
)

const sampleSVG = `<!-- @license lucide-static v1.0.0 - ISC -->
<svg
  class="lucide lucide-test-icon"
  xmlns="http://www.w3.org/2000/svg"
  width="24"
  height="24"
  viewBox="0 0 24 24"
  fill="none"
  stroke="currentColor"
  stroke-width="2"
  stroke-linecap="round"
  stroke-linejoin="round"
>
  <path d="M0 0h24v24H0z" />
  <circle cx="12" cy="12" r="4" />
</svg>
`

func TestParseSVGCompactsMarkup(t *testing.T) {
	body, err := parseSVG("test-icon", []byte(sampleSVG))
	if err != nil {
		t.Fatal(err)
	}
	want := `<path d="M0 0h24v24H0z" /><circle cx="12" cy="12" r="4" />`
	if body != want {
		t.Errorf("body = %q, want %q", body, want)
	}
}

func TestParseSVGRejectsChangesThatNeedReview(t *testing.T) {
	for name, source := range map[string]string{
		"stroke width":    strings.Replace(sampleSVG, `stroke-width="2"`, `stroke-width="1.5"`, 1),
		"unsupported":     strings.Replace(sampleSVG, `<circle cx="12" cy="12" r="4" />`, `<g><circle cx="12" cy="12" r="4" /></g>`, 1),
		"raw backtick":    strings.Replace(sampleSVG, `r="4"`, "r=\"4\" data-x=`", 1),
		"unexpected text": strings.Replace(sampleSVG, `<path`, `hello<path`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseSVG("test-icon", []byte(source)); err == nil {
				t.Fatal("parseSVG accepted an invalid source")
			}
		})
	}
}

func TestGoName(t *testing.T) {
	for input, want := range map[string]string{
		"search":       "Search",
		"a-arrow-down": "AArrowDown",
		"axis-3d":      "Axis3d",
		"3d":           "Icon3d",
	} {
		if got := goName(input); got != want {
			t.Errorf("goName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPrepareIconsHandlesNameCollisions(t *testing.T) {
	icons, err := prepareIcons([]icon{
		{Name: "x-0-1", Body: "<path />"},
		{Name: "x-01", Body: "<path />"},
		{Name: "x01-alias", Body: "<circle />"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		name    string
		goName  string
		aliasOf string
	}{
		{"x-0-1", "X01", ""},
		{"x-01", "X01Alias2", "X01"},
		{"x01-alias", "X01Alias", ""},
	}
	for i, ic := range icons {
		if ic.Name != want[i].name || ic.GoName != want[i].goName || ic.AliasOf != want[i].aliasOf {
			t.Errorf("icon %d = (%q, %q, %q), want %+v", i, ic.Name, ic.GoName, ic.AliasOf, want[i])
		}
	}
}
