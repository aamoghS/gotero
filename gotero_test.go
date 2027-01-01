package gotero_test

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aamoghS/gotero/v3"
	"github.com/aamoghS/gotero/v3/zotero"
)

// These compile only while the root types are aliases of the zotero types.
var (
	_ *zotero.Client      = (*gotero.Client)(nil)
	_ *zotero.APIError    = (*gotero.APIError)(nil)
	_ zotero.List[string] = gotero.List[string]{}
	_ zotero.Option       = gotero.Option(nil)
)

func TestRootImportPathWorksWithZoteroValues(t *testing.T) {
	var agent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent = r.UserAgent()
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c, err := gotero.New(gotero.Library{Type: gotero.GroupLibrary, ID: "1"}, "", gotero.WithBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Item(t.Context(), "ABCD2345", nil)
	var apiErr *zotero.APIError
	if !errors.Is(err, gotero.ErrNotFound) || !errors.Is(err, zotero.ErrNotFound) || !errors.As(err, &apiErr) {
		t.Fatalf("404 gave %v", err)
	}
	if agent != "gotero/3" {
		t.Fatalf("User-Agent = %q, want gotero/3", agent)
	}
}

// A name added to package zotero must also be added to gotero.go, as the same
// type, value or function.
func TestRootReexportsEveryExportedName(t *testing.T) {
	sources, err := filepath.Glob("zotero/*.go")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, path := range sources {
		if !strings.HasSuffix(path, "_test.go") {
			want = append(want, slices.Collect(maps.Keys(exported(t, path)))...)
		}
	}
	got := exported(t, "gotero.go")
	for _, name := range want {
		if target, ok := got[name]; !ok {
			t.Errorf("gotero.go does not re-export zotero.%s", name)
		} else if target != "zotero."+name {
			t.Errorf("gotero.%s is %q, want zotero.%s", name, target, name)
		}
	}
	if len(got) != len(want) {
		t.Errorf("gotero.go exports %d names, package zotero %d", len(got), len(want))
	}
}

// exported maps each exported top-level name in a file to what it stands for:
// the alias target, the assigned value, or the function its body returns.
func exported(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	add := func(name *ast.Ident, target ast.Expr) {
		if !name.IsExported() {
			return
		}
		switch x := target.(type) {
		case *ast.IndexExpr:
			target = x.X
		case *ast.IndexListExpr:
			target = x.X
		case *ast.CallExpr:
			target = x.Fun
		}
		names[name.Name] = ""
		if sel, ok := target.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok {
				names[name.Name] = pkg.Name + "." + sel.Sel.Name
			}
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv != nil {
				continue
			}
			var result ast.Expr
			if len(d.Body.List) == 1 {
				if r, ok := d.Body.List[0].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
					result = r.Results[0]
				}
			}
			add(d.Name, result)
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					var target ast.Expr
					if s.Assign.IsValid() {
						target = s.Type
					}
					add(s.Name, target)
				case *ast.ValueSpec:
					for i, name := range s.Names {
						var value ast.Expr
						if i < len(s.Values) {
							value = s.Values[i]
						}
						add(name, value)
					}
				}
			}
		}
	}
	return names
}
