package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// appSources parses the package's own files, its tests and i18n left out.
func appSources(t *testing.T) (*token.FileSet, []*ast.File) {
	t.Helper()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") || strings.HasPrefix(name, "i18n") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	return fset, files
}

func selName(e ast.Expr) (pkg, name string) {
	if sel, ok := e.(*ast.SelectorExpr); ok {
		if id, ok := sel.X.(*ast.Ident); ok {
			return id.Name, sel.Sel.Name
		}
		return "", sel.Sel.Name
	}
	if id, ok := e.(*ast.Ident); ok {
		return "", id.Name
	}
	return "", ""
}

func hanLit(e ast.Expr) (string, bool) {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(bl.Value)
	return s, err == nil
}

// What the window shows goes through tl: text, labels, placeholders,
// tooltips, menu items, dialogs and notifications, and selects through
// trSelect.
func TestShownTextGoesThroughTl(t *testing.T) {
	fset, files := appSources(t)
	plain := func(e ast.Expr) bool {
		if s, ok := hanLit(e); ok {
			return !hasHan(s)
		}
		switch x := e.(type) {
		case *ast.BasicLit:
			return true
		case *ast.CallExpr:
			pkg, name := selName(x.Fun)
			if pkg == "" && name == "tl" || pkg == "strconv" {
				return true
			}
			if pkg == "fmt" && len(x.Args) > 0 {
				s, ok := hanLit(x.Args[0])
				return ok && !hasHan(s)
			}
		}
		return false
	}
	report := func(e ast.Node, what string) {
		t.Errorf("%s: %s shown without tl", fset.Position(e.Pos()), what)
	}
	check := func(e ast.Expr, what string) {
		if !plain(e) {
			report(e, what)
		}
	}
	checkKV := func(cl *ast.CompositeLit) {
		for _, el := range cl.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if k, ok := kv.Key.(*ast.Ident); ok {
					switch k.Name {
					case "Label", "Title", "Body", "Message", "ToolTip", "Tooltip", "Placeholder", "Description", "Subtitle":
						check(kv.Value, k.Name)
					}
				}
			}
		}
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				pkg, name := selName(x.Fun)
				switch {
				case pkg == "ui" && (name == "Text" || name == "Button" || name == "Link") && len(x.Args) >= 2:
					check(x.Args[1], "ui."+name)
				case pkg == "ui" && name == "Checkbox" && len(x.Args) == 3:
					check(x.Args[2], "ui.Checkbox")
				case pkg == "ui" && name == "Select":
					report(x, "ui.Select (use trSelect)")
				case pkg != "ui" && pkg != "mygo" && (name == "Label" || name == "Placeholder" || name == "Tooltip" || name == "Toast") && len(x.Args) == 1:
					if _, ok := x.Fun.(*ast.SelectorExpr); ok {
						check(x.Args[0], name)
					}
				}
			case *ast.CompositeLit:
				pkg, _ := selName(x.Type)
				if pkg == "ui" || pkg == "mygo" {
					checkKV(x)
				}
				if at, ok := x.Type.(*ast.ArrayType); ok {
					elt := at.Elt
					if st, ok := elt.(*ast.StarExpr); ok {
						elt = st.X
					}
					if pkg, _ := selName(elt); pkg == "ui" || pkg == "mygo" {
						for _, el := range x.Elts {
							if cl, ok := el.(*ast.CompositeLit); ok && cl.Type == nil {
								checkKV(cl)
							}
						}
					}
				}
			}
			return true
		})
	}
}
