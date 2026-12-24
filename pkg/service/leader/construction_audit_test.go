package leader

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type constructionSite struct {
	File     string
	Line     int
	Function string
	Kind     string
	Stub     bool
	Seam     bool
}

func TestNonStubLeaderConstructionUsesListenerFreeTelemetry(t *testing.T) {
	testSites, productionSites := auditConstruction(t, repoRoot(t))
	var violations []string
	for _, site := range testSites {
		if site.Kind == "NewLeader" && !site.Stub && !site.Seam {
			violations = append(violations, fmt.Sprintf("%s:%d %s constructs a non-stub leader without telemetry/no-listener configuration", site.File, site.Line, site.Function))
		}
		if site.Kind != "NewLeader" && !site.Seam {
			violations = append(violations, fmt.Sprintf("%s:%d %s calls %s without telemetry/no-listener configuration", site.File, site.Line, site.Function, site.Kind))
		}
	}
	if len(violations) > 0 {
		t.Fatalf("construction audit requires every non-stub test construction to use the telemetry/no-listener seam:\n%s", strings.Join(violations, "\n"))
	}

	for _, site := range testSites {
		t.Logf("TEST %s:%d %s %s stub=%t telemetry=%t", site.File, site.Line, site.Function, site.Kind, site.Stub, site.Seam)
	}
	for _, site := range productionSites {
		t.Logf("PRODUCTION %s:%d %s %s", site.File, site.Line, site.Function, site.Kind)
	}
}

func auditConstruction(t *testing.T, root string) (testSites, productionSites []constructionSite) {
	t.Helper()
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "vendor", "node_modules", ".orca":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		isTest := strings.HasSuffix(entry.Name(), "_test.go")
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			name, ok := calledName(call)
			if !ok || (name != "NewLeader" && name != "NewActorSysController" && name != "initOtel") {
				return true
			}
			pos := fset.Position(call.Pos())
			site := constructionSite{
				File:     rel,
				Line:     pos.Line,
				Function: enclosingFunction(file, call.Pos()),
				Kind:     name,
			}
			if isTest {
				if name == "NewLeader" {
					site.Stub, site.Seam = leaderCallConfig(call)
				} else {
					site.Seam = actorCallHasTelemetry(call)
				}
				testSites = append(testSites, site)
			} else {
				productionSites = append(productionSites, site)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk construction audit: %v", err)
	}
	sort.Slice(testSites, func(i, j int) bool {
		if testSites[i].File == testSites[j].File {
			return testSites[i].Line < testSites[j].Line
		}
		return testSites[i].File < testSites[j].File
	})
	sort.Slice(productionSites, func(i, j int) bool {
		if productionSites[i].File == productionSites[j].File {
			return productionSites[i].Line < productionSites[j].Line
		}
		return productionSites[i].File < productionSites[j].File
	})
	return testSites, productionSites
}

func calledName(call *ast.CallExpr) (string, bool) {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name, true
	case *ast.SelectorExpr:
		return fn.Sel.Name, true
	}
	return "", false
}

func enclosingFunction(file *ast.File, pos token.Pos) string {
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Pos() > pos || fn.End() < pos {
			continue
		}
		if fn.Recv != nil {
			return "method " + fn.Name.Name
		}
		return fn.Name.Name
	}
	return "<file>"
}

func leaderCallConfig(call *ast.CallExpr) (stub, seam bool) {
	if len(call.Args) < 2 {
		return false, false
	}
	literal, ok := call.Args[1].(*ast.CompositeLit)
	if !ok {
		return false, false
	}
	for _, elt := range literal.Elts {
		field, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := field.Key.(*ast.Ident)
		if !ok {
			continue
		}
		switch key.Name {
		case "Stub":
			value, ok := field.Value.(*ast.Ident)
			stub = ok && value.Name == "true"
		case "Telemetry", "TelemetryFactory", "DisableMetricsListener":
			seam = true
		}
	}
	return stub, seam
}

func actorCallHasTelemetry(call *ast.CallExpr) bool {
	for _, arg := range call.Args {
		literal, ok := arg.(*ast.CompositeLit)
		if !ok {
			continue
		}
		for _, elt := range literal.Elts {
			field, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := field.Key.(*ast.Ident)
			if ok && (key.Name == "Telemetry" || key.Name == "TelemetryFactory" || key.Name == "DisableMetricsListener") {
				return true
			}
		}
	}
	return false
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := filepath.Abs(filepath.Join(dir, "go.mod")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
				return dir
			}
		}
		if parent := filepath.Dir(dir); parent != dir {
			dir = parent
			continue
		}
		t.Fatal("go.mod not found")
		return ""
	}
}
