// Package icons exposes the complete Lucide icon set to MyGo views.
//
// Every icon is a separate exported function in icons_gen.go, for example
// icons.Search and icons.ChevronRight. Each returns a *ui.SVG parsed on first
// use and cached afterwards. There is deliberately no registry of all icons:
// an icon that a program never asks for is not linked into its binary.
//
// Use an icon like any other MyGo SVG:
//
//	ui.Icon(icons.Search()).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted))
//
// The size and color attributes accept values, signals and functions, so an
// icon can follow layout and theme changes without being remade:
//
//	size := ui.NewSignal[float32](16)
//	color := ui.NewSignal[s.Color](s.Palette.TextMuted)
//	ui.Icon(icons.Search()).Style(s.Width(size), s.Height(size), s.TextColor(color))
//
// Icons are generated from lucide-static; regenerate them with:
//
//	go generate ./internal/icons
//
// To move to another Lucide release, change defaultVersion in gen/main.go.
package icons

import (
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:generate go run ./gen

const (
	svgOpen  = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">`
	svgClose = `</svg>`
)

// svgCache holds only the icons a program has actually asked for. The markup
// is a good cache key: aliases with identical markup can share one parsed SVG.
var svgCache sync.Map // map[string]*ui.SVG

func icon(markup string) *ui.SVG {
	if cached, ok := svgCache.Load(markup); ok {
		return cached.(*ui.SVG)
	}
	parsed := ui.MustParseSVG([]byte(svgOpen + markup + svgClose))
	actual, _ := svgCache.LoadOrStore(markup, parsed)
	return actual.(*ui.SVG)
}
