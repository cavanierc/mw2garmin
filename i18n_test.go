package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"mw2garmin/internal/i18n"
)

// Functions whose first argument is a French message they translate themselves.
var translators = map[string][]string{
	"gui.go":                    {"g.logf", "tr", "trf"},
	"internal/fit/fit.go":       {"invalid"},
	"internal/syncer/syncer.go": {"s.say"},
}

// Text that is not a message: names, protocol values, formats.
var notMessages = map[string]bool{
	"Garmin": true, "Garmin Connect": true, "HTTP 409": true, "Bearer ": true, "English": true, "Français": true,
	"MyWhoosh to Garmin":                   true,
	"MyWhoosh → Garmin Connect":            true,
	"application/json, text/plain, */*":    true,
	"device trust":                         true,
	"[http] %s %s%s → %s\n":                true,
	"%s  %8s  %5.1f km  %-32s  %s  [%s]\n": true,
	"Edge 530":                             true, "Edge 830": true, "Edge 1030 Plus": true, "fēnix 7": true,
	"Forerunner 955": true, "Edge 840": true, "Forerunner 965": true, "fēnix 8": true,
	"login garmin": true, "device set": true,
	// request headers and form fields
	"Accept": true, "Origin": true, "Referer": true, "Authorization": true, "Android": true,
	"Username": true, "Password": true, "Platform": true, "Action": true,
	"Contents": true, // folder of a macOS application
}

var (
	verb       = regexp.MustCompile(`%[-+ #0-9.]*[a-zA-Z]`)
	frenchMark = regexp.MustCompile(` [:;!?]|[«»]`) // punctuation that English writes differently
	singleWord = regexp.MustCompile(`^[A-ZÀ-Ý][a-zà-ÿ]{3,}$`)
)

func callee(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return callee(x.X) + "." + x.Sel.Name
	}
	return "?"
}

// looksLikeText tells prose from identifiers and protocol strings.
func looksLikeText(s string) bool {
	if strings.HasPrefix(s, "Mozilla/") || strings.HasPrefix(s, "com.garmin.") { // user agents
		return false
	}
	if singleWord.MatchString(s) {
		return true
	}
	letters := 0
	for _, r := range verb.ReplaceAllString(s, "") {
		if r > 127 && unicode.IsLetter(r) {
			return true
		}
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return letters >= 3 && strings.Contains(strings.TrimSpace(s), " ") && !strings.Contains(s, "://")
}

// hasWords reports whether a message has anything to translate.
func hasWords(s string) bool {
	for _, r := range verb.ReplaceAllString(s, "") {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// TestEveryMessageHasItsEnglish reads the code: every French message must go
// through package i18n and have an English version with the same verbs, and
// no other piece of prose may be left in the code.
func TestEveryMessageHasItsEnglish(t *testing.T) {
	catalog := i18n.Translations()
	used := map[string]bool{}
	var missing []string
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && path != "." || d.Name() == "dist" || d.Name() == "tools" {
				return filepath.SkipDir
			}
			return nil
		}
		path = filepath.ToSlash(path)
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || path == "internal/i18n/en.go" {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		skip := map[*ast.BasicLit]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.ImportSpec:
				skip[x.Path] = true
			case *ast.Field:
				if x.Tag != nil {
					skip[x.Tag] = true
				}
			case *ast.ValueSpec: // long texts kept whole in both languages
				for i, name := range x.Names {
					if len(x.Values) != len(x.Names) {
						break
					}
					if lit, ok := x.Values[i].(*ast.BasicLit); ok && (strings.HasSuffix(name.Name, "FR") || strings.HasSuffix(name.Name, "EN")) {
						skip[lit] = true
					}
				}
			case *ast.CallExpr:
				name := callee(x.Fun)
				if (name == "errors.New" || name == "fmt.Errorf") && len(x.Args) > 0 {
					if lit, ok := x.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if v, _ := strconv.Unquote(lit.Value); hasWords(v) {
							t.Errorf("%s: error text that does not go through package i18n: %q", fset.Position(lit.Pos()), v)
						}
					}
				}
				translating := strings.HasPrefix(name, "i18n.") && name != "i18n.Set" && name != "i18n.Parse"
				for _, own := range translators[path] {
					translating = translating || name == own
				}
				if !translating || len(x.Args) == 0 {
					return true
				}
				lit, ok := x.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				skip[lit] = true
				fr, _ := strconv.Unquote(lit.Value)
				used[fr] = true
				en, ok := catalog[fr]
				if !ok {
					if hasWords(fr) || frenchMark.MatchString(fr) {
						missing = append(missing, fr)
					}
					return true
				}
				if a, b := verb.FindAllString(fr, -1), verb.FindAllString(en, -1); strings.Join(a, " ") != strings.Join(b, " ") {
					t.Errorf("%s: the English version has other verbs\n  fr: %q\n  en: %q", fset.Position(lit.Pos()), fr, en)
				}
			}
			return true
		})
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || skip[lit] {
				return true
			}
			if v, _ := strconv.Unquote(lit.Value); looksLikeText(v) && !notMessages[v] {
				t.Errorf("%s: text that does not go through package i18n: %q", fset.Position(lit.Pos()), v)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) > 0 {
		if out := os.Getenv("MW2GARMIN_I18N_MISSING"); out != "" {
			var b strings.Builder
			seen := map[string]bool{}
			for _, m := range missing {
				if !seen[m] {
					seen[m] = true
					b.WriteString(strconv.Quote(m) + "\n")
				}
			}
			_ = os.WriteFile(out, []byte(b.String()), 0o644)
		}
		t.Errorf("%d message(s) without an English version, the first one: %q", len(missing), missing[0])
	}
	var stale []string
	for fr := range catalog {
		if !used[fr] {
			stale = append(stale, fr)
		}
	}
	sort.Strings(stale)
	for _, fr := range stale {
		t.Errorf("the catalog translates a message the code no longer has: %q", fr)
	}
}
