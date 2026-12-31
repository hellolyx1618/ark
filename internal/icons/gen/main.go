// Command gen generates this project's Lucide icon package from Lucide's
// static SVG distribution.
//
// By default it downloads a pinned lucide-static release from npm, checks the
// tarball's integrity, and writes icons_gen.go and icons_test.go. Pass -src to
// generate from an already unpacked icons directory instead.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	defaultVersion = "1.94.0"

	maxMetadataBytes = 1 << 20
	maxTarballBytes  = 128 << 20
	maxIconBytes     = 64 << 10
)

var lucideNameRE = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type icon struct {
	Name    string // Lucide's kebab-case name
	GoName  string // exported Go identifier
	AliasOf string // Go name of the canonical icon when names collide and artwork matches
	Body    string // markup inside the root SVG element
}

func main() {
	version := flag.String("version", defaultVersion, "lucide-static release to download")
	src := flag.String("src", "", "directory of Lucide SVG files instead of downloading")
	out := flag.String("out", "icons_gen.go", "generated Go source")
	testOut := flag.String("testout", "icons_test.go", "generated Go test; empty to skip")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	var (
		icons []icon
		err   error
	)
	if *src != "" {
		icons, err = loadDir(*src)
	} else {
		icons, err = loadRemote(ctx, &http.Client{}, *version)
	}
	if err != nil {
		slog.Error("lucidegen 失败", "err", err)
		os.Exit(1)
	}

	icons, err = prepareIcons(icons)
	if err != nil {
		slog.Error("lucidegen 失败", "err", err)
		os.Exit(1)
	}
	source, err := renderIcons(*version, icons)
	if err != nil {
		slog.Error("lucidegen 失败", "err", err)
		os.Exit(1)
	}
	if err := writeFile(*out, source); err != nil {
		slog.Error("lucidegen 失败", "err", err)
		os.Exit(1)
	}
	if *testOut != "" {
		tests, err := renderTests(*version, icons)
		if err != nil {
			slog.Error("lucidegen 失败", "err", err)
			os.Exit(1)
		}
		if err := writeFile(*testOut, tests); err != nil {
			slog.Error("lucidegen 失败", "err", err)
			os.Exit(1)
		}
	}

	slog.Info("generated icons", "count", len(icons), "version", *version, "out", *out)
}

func loadDir(dir string) ([]icon, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var icons []icon
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || filepath.Ext(name) != ".svg" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		body, err := parseSVG(strings.TrimSuffix(name, ".svg"), data)
		if err != nil {
			return nil, err
		}
		icons = append(icons, icon{Name: strings.TrimSuffix(name, ".svg"), Body: body})
	}
	if len(icons) == 0 {
		return nil, fmt.Errorf("no .svg files in %s", dir)
	}
	return icons, nil
}

func loadRemote(ctx context.Context, client *http.Client, version string) ([]icon, error) {
	metadataURL := "https://registry.npmjs.org/lucide-static/" + url.PathEscape(version)
	metadata, err := get(ctx, client, metadataURL, maxMetadataBytes)
	if err != nil {
		return nil, fmt.Errorf("read lucide-static %s metadata: %w", version, err)
	}
	var meta struct {
		Dist struct {
			Tarball   string `json:"tarball"`
			Integrity string `json:"integrity"`
		} `json:"dist"`
	}
	if err := json.Unmarshal(metadata, &meta); err != nil {
		return nil, fmt.Errorf("decode lucide-static %s metadata: %w", version, err)
	}
	if meta.Dist.Tarball == "" || meta.Dist.Integrity == "" {
		return nil, fmt.Errorf("lucide-static %s metadata has no tarball integrity", version)
	}
	tarball, err := get(ctx, client, meta.Dist.Tarball, maxTarballBytes)
	if err != nil {
		return nil, fmt.Errorf("download lucide-static %s: %w", version, err)
	}
	if err := verifyIntegrity(tarball, meta.Dist.Integrity); err != nil {
		return nil, fmt.Errorf("verify lucide-static %s tarball: %w", version, err)
	}
	return readTarball(tarball)
}

func get(ctx context.Context, client *http.Client, target string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ark-lucidegen")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", target, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("GET %s: response exceeds %d bytes", target, limit)
	}
	return data, nil
}

// verifyIntegrity checks the Subresource Integrity value published by npm.
func verifyIntegrity(data []byte, integrity string) error {
	for _, item := range strings.Fields(integrity) {
		alg, want, ok := strings.Cut(item, "-")
		if !ok {
			continue
		}
		var (
			h    hash.Hash
			size int
		)
		switch alg {
		case "sha256":
			h, size = sha256.New(), sha256.Size
		case "sha512":
			h, size = sha512.New(), sha512.Size
		default:
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(want)
		if err != nil || len(decoded) != size {
			continue
		}
		_, _ = h.Write(data)
		if bytes.Equal(h.Sum(nil), decoded) {
			return nil
		}
		return fmt.Errorf("%s digest does not match %s", alg, want)
	}
	return errors.New("no supported sha256 or sha512 integrity value")
}

func readTarball(data []byte) ([]icon, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	var icons []icon
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			continue
		}
		name := path.Clean(header.Name)
		const prefix = "package/icons/"
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		base := strings.TrimPrefix(name, prefix)
		if base == "" || strings.Contains(base, "/") || !strings.HasSuffix(base, ".svg") {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxIconBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxIconBytes {
			return nil, fmt.Errorf("%s exceeds %d bytes", name, maxIconBytes)
		}
		iconName := strings.TrimSuffix(base, ".svg")
		body, err := parseSVG(iconName, data)
		if err != nil {
			return nil, err
		}
		icons = append(icons, icon{Name: iconName, Body: body})
	}
	if len(icons) == 0 {
		return nil, errors.New("tarball contains no package/icons/*.svg files")
	}
	return icons, nil
}

var allowedShapes = map[string]bool{
	"path": true, "circle": true, "rect": true, "line": true,
	"polyline": true, "polygon": true, "ellipse": true,
}

// parseSVG validates a Lucide icon and returns the markup inside its root
// element, compacted for a Go raw string literal.
func parseSVG(name string, data []byte) (string, error) {
	if !lucideNameRE.MatchString(name) {
		return "", fmt.Errorf("%s: invalid icon name", name)
	}
	source := stripComments(string(data))
	start := strings.Index(source, "<svg")
	if start < 0 {
		return "", fmt.Errorf("%s: no <svg> element", name)
	}
	end := strings.LastIndex(source, "</svg>")
	if end < start {
		return "", fmt.Errorf("%s: no closing </svg>", name)
	}
	doc := source[start : end+len("</svg>")]

	if err := checkSVG(name, doc); err != nil {
		return "", err
	}
	openEnd := strings.Index(doc, ">")
	if openEnd < 0 {
		return "", fmt.Errorf("%s: unterminated <svg> element", name)
	}
	var body strings.Builder
	for _, line := range strings.Split(doc[openEnd+1:len(doc)-len("</svg>")], "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			body.WriteString(line)
		}
	}
	if body.Len() == 0 {
		return "", fmt.Errorf("%s: icon has no shapes", name)
	}
	if strings.ContainsAny(body.String(), "`\r") {
		return "", fmt.Errorf("%s: icon markup cannot be placed in a Go raw string literal", name)
	}
	return body.String(), nil
}

func checkSVG(name, doc string) error {
	wantRoot := map[string]string{
		"viewBox":         "0 0 24 24",
		"fill":            "none",
		"stroke":          "currentColor",
		"stroke-width":    "2",
		"stroke-linecap":  "round",
		"stroke-linejoin": "round",
	}
	dec := xml.NewDecoder(strings.NewReader(doc))
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%s: invalid SVG: %w", name, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				if t.Name.Local != "svg" {
					return fmt.Errorf("%s: root element is <%s>, want <svg>", name, t.Name.Local)
				}
				attrs := make(map[string]string, len(t.Attr))
				for _, attr := range t.Attr {
					if attr.Name.Space == "" {
						attrs[attr.Name.Local] = attr.Value
					}
				}
				for attr, want := range wantRoot {
					if got := attrs[attr]; got != want {
						return fmt.Errorf("%s: root %s is %q, want %q (review the generator before updating Lucide)", name, attr, got, want)
					}
				}
			} else if !allowedShapes[t.Name.Local] {
				return fmt.Errorf("%s: unsupported element <%s>", name, t.Name.Local)
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth > 0 && strings.TrimSpace(string(t)) != "" {
				return fmt.Errorf("%s: unexpected text inside SVG: %q", name, strings.TrimSpace(string(t)))
			}
		case xml.Directive:
			return fmt.Errorf("%s: unsupported XML directive", name)
		}
	}
	if depth != 0 {
		return fmt.Errorf("%s: unbalanced SVG elements", name)
	}
	return nil
}

func stripComments(source string) string {
	var out strings.Builder
	for {
		start := strings.Index(source, "<!--")
		if start < 0 {
			out.WriteString(source)
			return out.String()
		}
		out.WriteString(source[:start])
		end := strings.Index(source[start+len("<!--"):], "-->")
		if end < 0 {
			// Let the XML decoder report the malformed comment.
			out.WriteString(source[start:])
			return out.String()
		}
		source = source[start+len("<!--")+end+len("-->"):]
	}
}

func prepareIcons(icons []icon) ([]icon, error) {
	sort.Slice(icons, func(i, j int) bool { return icons[i].Name < icons[j].Name })

	// Reserve every natural name first. Lucide has a few alias pairs that spell
	// numeric names differently (arrow-down-0-1 and arrow-down-01, for example),
	// which both become ArrowDown01. Keep every icon reachable: the first name
	// keeps the natural Go name and the later ones get an Alias suffix.
	groups := make(map[string][]int)
	var bases []string
	for i := range icons {
		base := goName(icons[i].Name)
		if len(groups[base]) == 0 {
			bases = append(bases, base)
		}
		groups[base] = append(groups[base], i)
	}
	sort.Strings(bases)

	used := make(map[string]bool, len(icons))
	for _, base := range bases {
		used[base] = true
		for _, index := range groups[base] {
			icons[index].GoName = base
		}
	}
	for _, base := range bases {
		indices := groups[base]
		canonical := icons[indices[0]]
		for _, index := range indices[1:] {
			name := base + "Alias"
			for n := 2; used[name]; n++ {
				name = fmt.Sprintf("%sAlias%d", base, n)
			}
			used[name] = true
			icons[index].GoName = name
			if icons[index].Body == canonical.Body {
				icons[index].AliasOf = canonical.GoName
			}
		}
	}
	return icons, nil
}

func goName(name string) string {
	var out strings.Builder
	upperNext := true
	for _, r := range name {
		if r == '-' {
			upperNext = true
			continue
		}
		if upperNext {
			r = unicode.ToUpper(r)
			upperNext = false
		}
		out.WriteRune(r)
	}
	result := out.String()
	if result == "" {
		return "Icon"
	}
	if unicode.IsDigit(firstRune(result)) {
		result = "Icon" + result
	}
	return result
}

func firstRune(s string) rune {
	for _, r := range s {
		return r
	}
	return 0
}

func renderIcons(version string, icons []icon) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by internal/icons/gen; DO NOT EDIT.\n\n")
	b.WriteString("// Icons in this file are derived from Lucide (https://lucide.dev), licensed\n")
	b.WriteString("// under the ISC License. See LICENSE in this directory.\n\n")
	b.WriteString("package icons\n\n")
	b.WriteString("import \"github.com/egoist/mygo/ui\"\n\n")
	fmt.Fprintf(&b, "// LucideVersion is the lucide-static release these icons were generated from.\nconst LucideVersion = %q\n\n", version)
	for _, ic := range icons {
		if ic.AliasOf != "" {
			fmt.Fprintf(&b, "// %s is the Lucide %q icon, an alias of %s.\n", ic.GoName, ic.Name, ic.AliasOf)
			fmt.Fprintf(&b, "func %s() *ui.SVG {\n\treturn %s()\n}\n\n", ic.GoName, ic.AliasOf)
		} else {
			fmt.Fprintf(&b, "// %s is the Lucide %q icon.\n", ic.GoName, ic.Name)
			fmt.Fprintf(&b, "func %s() *ui.SVG {\n\treturn icon(`%s`)\n}\n\n", ic.GoName, ic.Body)
		}
	}
	result, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("format generated source: %w", err)
	}
	return result, nil
}

func renderTests(version string, icons []icon) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("// Code generated by internal/icons/gen; DO NOT EDIT.\n\n")
	fmt.Fprintf(&b, "// This test exercises every icon generated from lucide-static v%s.\n\n", version)
	b.WriteString("package icons\n\n")
	b.WriteString("import (\n\t\"testing\"\n\n\t\"github.com/egoist/mygo/ui\"\n)\n\n")
	b.WriteString("func TestGeneratedIcons(t *testing.T) {\n")
	b.WriteString("\ttests := []struct {\n\t\tname string\n\t\ticon func() *ui.SVG\n\t}{\n")
	for _, ic := range icons {
		fmt.Fprintf(&b, "\t\t{%q, %s},\n", ic.Name, ic.GoName)
	}
	b.WriteString("\t}\n")
	b.WriteString("\tfor _, test := range tests {\n")
	b.WriteString("\t\tt.Run(test.name, func(t *testing.T) {\n")
	b.WriteString("\t\t\tsvg := test.icon()\n")
	b.WriteString("\t\t\tif svg == nil {\n\t\t\t\tt.Fatal(\"icon returned nil\")\n\t\t\t}\n")
	b.WriteString("\t\t\tif unsupported := svg.Unsupported(); len(unsupported) != 0 {\n")
	b.WriteString("\t\t\t\tt.Fatalf(\"unsupported SVG features: %v\", unsupported)\n\t\t\t}\n")
	b.WriteString("\t\t\tif again := test.icon(); again != svg {\n\t\t\t\tt.Fatal(\"icon parser did not reuse the cached SVG\")\n\t\t\t}\n")
	b.WriteString("\t\t})\n")
	b.WriteString("\t}\n")
	b.WriteString("}\n")
	result, err := format.Source(b.Bytes())
	if err != nil {
		return nil, fmt.Errorf("format generated tests: %w", err)
	}
	return result, nil
}

func writeFile(name string, data []byte) error {
	dir := filepath.Dir(name)
	tmp, err := os.CreateTemp(dir, ".lucidegen-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, name)
}
