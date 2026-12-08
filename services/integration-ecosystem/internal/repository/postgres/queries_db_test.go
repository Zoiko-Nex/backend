package postgres

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestEveryQueryPreparesAgainstTheMigratedSchema asks Postgres to PREPARE
// every SQL statement this package passes to Exec, Query or QueryRow. PREPARE
// checks table and column names and parameter types without running anything,
// so a query naming a column no migration created (SQLSTATE 42703), or a
// parameter used with two types (42P08), fails here instead of on the first
// production call. Both shipped before this test existed.
//
// Statements assembled at run time (a string built with a variable part) can
// only be checked by a test that runs them; they are counted, not failed.
//
// Needs INTEGRATION_TEST_DSN migrated to the latest migration; skips without it.
func TestEveryQueryPreparesAgainstTheMigratedSchema(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked, dynamic := 0, 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		for _, q := range extractQueries(t, path, &dynamic) {
			checked++
			if _, err := conn.Conn().Prepare(ctx, "", q.sql); err != nil {
				t.Errorf("%s: %v", q.pos, err)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no queries found; the extractor is broken")
	}
	t.Logf("prepared %d statements; %d are built at run time and not checked here", checked, dynamic)
}

type sourceQuery struct {
	pos string
	sql string
}

// extractQueries returns the constant SQL passed as the second argument of
// Exec, Query and QueryRow calls in one file. Package-level string constants
// in the same file are folded in, so `SELECT `+columns+` FROM …` resolves.
func extractQueries(t *testing.T, path string, dynamic *int) []sourceQuery {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]string{}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i < len(vs.Values) {
					if s, ok := foldString(vs.Values[i], consts); ok {
						consts[name.Name] = s
					}
				}
			}
		}
	}
	var out []sourceQuery
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Exec", "Query", "QueryRow":
		default:
			return true
		}
		sql, ok := foldString(call.Args[1], consts)
		if !ok {
			*dynamic++
			return true
		}
		upper := strings.ToUpper(sql)
		if !strings.Contains(upper, "SELECT") && !strings.Contains(upper, "INSERT") &&
			!strings.Contains(upper, "UPDATE") && !strings.Contains(upper, "DELETE") {
			return true
		}
		out = append(out, sourceQuery{pos: fset.Position(call.Pos()).String(), sql: sql})
		return true
	})
	return out
}

// foldString evaluates string literals, same-file constants and +.
func foldString(e ast.Expr, consts map[string]string) (string, bool) {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(v.Value)
		return s, err == nil
	case *ast.Ident:
		s, ok := consts[v.Name]
		return s, ok
	case *ast.ParenExpr:
		return foldString(v.X, consts)
	case *ast.BinaryExpr:
		if v.Op != token.ADD {
			return "", false
		}
		a, ok1 := foldString(v.X, consts)
		b, ok2 := foldString(v.Y, consts)
		return a + b, ok1 && ok2
	}
	return "", false
}
