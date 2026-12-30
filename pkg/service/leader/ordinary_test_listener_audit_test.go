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

// Ordinary tests run on developer hosts and in standard CI, so they must not
// open TCP listeners. Container-scoped networking belongs in test/integration,
// and production listener behavior is exercised through injected listeners.
var approvedProductionListenerFiles = map[string]string{
	"pkg/controller/actor/telemetry.go": "Production default listener; ordinary tests reach this path only through injected TelemetryConfig.Listen state.",
	"cmd/cli/client_address.go":         "Production CLI caller-reachable listener; ordinary tests inject port reservation instead of binding host sockets.",
}

var approvedContainerOnlyHelperFiles = map[string]string{
	"internal/testutil/consul/proxy.go": "FaultProxy is used only by test/integration for container-scoped Consul fault injection.",
}

type ordinaryListenerSite struct {
	File string
	Line int
	Kind string
}

func TestOrdinaryTestsDoNotOpenHostListeners(t *testing.T) {
	violations, approved := auditDirectListenerUses(t, repoRoot(t))
	if len(violations) > 0 {
		var lines []string
		for _, site := range violations {
			lines = append(lines, fmt.Sprintf("%s:%d calls %s", site.File, site.Line, site.Kind))
		}
		t.Fatalf("ordinary tests must use injected listeners; direct host binds are limited to approved files:\n%s", strings.Join(lines, "\n"))
	}

	for _, site := range approved {
		t.Logf("APPROVED %s:%d %s", site.File, site.Line, site.Kind)
	}
	for file, reason := range approvedProductionListenerFiles {
		t.Logf("PRODUCTION %s: %s", file, reason)
	}
	for file, reason := range approvedContainerOnlyHelperFiles {
		t.Logf("CONTAINER-ONLY %s: %s", file, reason)
	}
}

func TestOrdinaryListenerAuditCatchesDirectBinds(t *testing.T) {
	root := t.TempDir()
	fixtures := map[string]string{
		"pkg/controller/actor/telemetry_test.go": `package actor
import "net"
func bind() { _, _ = net.Listen("tcp", ":0") }
`,
		"pkg/service/leader/telemetry_isolation_test.go": `package leader
import "net"
func bind() { _, _ = net.Listen("tcp", "127.0.0.1:0") }
`,
		"pkg/service/leader/http_listener_test.go": `package leader
import "net/http"
func bind() { _ = http.ListenAndServe(":2222", nil) }
`,
		"pkg/controller/actor/httptest_listener_test.go": `package actor
import "net/http/httptest"
func bind() { _ = httptest.NewServer(nil) }
`,
		"pkg/service/leader/httptest_listener_test.go": `package leader
import "net/http/httptest"
func bind() { _ = httptest.NewServer(nil) }
`,
		"pkg/service/leader/httptest_variants_test.go": `package leader
import "net/http/httptest"
func tlsBind() { _ = httptest.NewTLSServer(nil) }
func unstartedBind() { _ = httptest.NewUnstartedServer(nil) }
`,
		"pkg/service/leader/aliased_httptest_listener_test.go": `package leader
import ht "net/http/httptest"
func bind() { _ = ht.NewServer(nil) }
`,
		"pkg/controller/actor/aliased_httptest_listener_test.go": `package actor
import ht "net/http/httptest"
func bind() { _ = ht.NewServer(nil) }
`,
		"pkg/controller/actor/aliased_net_listener_test.go": `package actor
import n "net"
func bind() { _, _ = n.Listen("tcp", ":0") }
`,
		"pkg/service/leader/aliased_httptest_variants_test.go": `package leader
import ht "net/http/httptest"
func tlsBind() { _ = ht.NewTLSServer(nil) }
func unstartedBind() { _ = ht.NewUnstartedServer(nil) }
`,
		"pkg/service/leader/string_literal_fixture_test.go": `package leader
const (
	directFixture = "net.Listen(\"tcp\", \"127.0.0.1:0\")"
	serverFixture = "httptest.NewServer(nil)"
	tlsFixture = "httptest.NewTLSServer(nil)"
	unstartedFixture = "httptest.NewUnstartedServer(nil)"
)
`,
		"pkg/service/leader/listener_helper.go": `package leader
import "net"
func bind() { _, _ = net.Listen("tcp", ":0") }
`,
		"pkg/controller/actor/telemetry.go": `package actor
import "net"
func bind() { _, _ = net.Listen("tcp", ":2222") }
`,
		"internal/testutil/consul/proxy.go": `package consul
import "net"
func bind() { _, _ = net.Listen("tcp", "127.0.0.1:0") }
`,
		"test/integration/container_only_test.go": `package integration
import "net"
func bind() { _, _ = net.Listen("tcp", "127.0.0.1:0") }
`,
	}
	for name, contents := range fixtures {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	violations, approved := auditDirectListenerUses(t, root)
	got := make(map[string]bool, len(violations))
	for _, site := range violations {
		got[site.File] = true
	}
	for _, want := range []string{
		"pkg/controller/actor/telemetry_test.go",
		"pkg/controller/actor/httptest_listener_test.go",
		"pkg/controller/actor/aliased_httptest_listener_test.go",
		"pkg/controller/actor/aliased_net_listener_test.go",
		"pkg/service/leader/telemetry_isolation_test.go",
		"pkg/service/leader/http_listener_test.go",
		"pkg/service/leader/httptest_listener_test.go",
		"pkg/service/leader/aliased_httptest_listener_test.go",
		"pkg/service/leader/httptest_variants_test.go",
		"pkg/service/leader/aliased_httptest_variants_test.go",
		"pkg/service/leader/listener_helper.go",
	} {
		if !got[want] {
			t.Errorf("audit did not reject %s", want)
		}
	}
	if got["pkg/service/leader/string_literal_fixture_test.go"] {
		t.Error("audit rejected listener-like string literals instead of call expressions")
	}
	for _, allowed := range []string{
		"pkg/controller/actor/telemetry.go",
		"internal/testutil/consul/proxy.go",
	} {
		if got[allowed] {
			t.Errorf("audit rejected approved listener file %s", allowed)
		}
	}
	if got["test/integration/container_only_test.go"] {
		t.Error("audit rejected container-only integration test")
	}
	approvedFiles := make(map[string]bool, len(approved))
	for _, site := range approved {
		approvedFiles[site.File] = true
	}
	if !approvedFiles["pkg/controller/actor/telemetry.go"] || !approvedFiles["internal/testutil/consul/proxy.go"] {
		t.Fatalf("approved listener files were not reported: %+v", approved)
	}
}

func TestOrdinaryListenerAuditUsesRepoRootFromNestedPackageDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/listeneraudit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtures := map[string]string{
		"pkg/controller/actor/httptest_listener_test.go": `package actor
import "net/http/httptest"
func bind() { _ = httptest.NewServer(nil) }
`,
		"pkg/service/leader/listener_test.go": `package leader
import "net"
func bind() { _, _ = net.Listen("tcp", "127.0.0.1:0") }
`,
	}
	for name, contents := range fixtures {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	nested := filepath.Join(root, "pkg", "controller", "compute")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)
	if got := repoRoot(t); got != root {
		t.Fatalf("repoRoot from nested directory = %q, want %q", got, root)
	}

	violations, _ := auditDirectListenerUses(t, repoRoot(t))
	got := make(map[string]bool, len(violations))
	for _, site := range violations {
		got[site.File] = true
	}
	for _, want := range []string{
		"pkg/controller/actor/httptest_listener_test.go",
		"pkg/service/leader/listener_test.go",
	} {
		if !got[want] {
			t.Errorf("audit from nested directory did not scan repo-root file %s", want)
		}
	}
}

func TestContainerListenerHelperStaysOutOfOrdinaryTests(t *testing.T) {
	violations := auditOrdinaryHelperUsage(t, repoRoot(t), "NewFaultProxy", "FaultProxy")
	if len(violations) > 0 {
		t.Fatalf("container-only listener helpers must not be used by ordinary tests:\n%s", strings.Join(violations, "\n"))
	}
}

func auditDirectListenerUses(t *testing.T, root string) (violations, approved []ordinaryListenerSite) {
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
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "test/integration/") {
			return nil
		}
		isTest := strings.HasSuffix(entry.Name(), "_test.go")

		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		imports := listenerImports(file)
		dotImports := listenerImportPaths(file)
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			kind, ok := directListenerCall(imports, dotImports, call)
			if !ok {
				return true
			}
			site := ordinaryListenerSite{
				File: rel,
				Line: fset.Position(call.Pos()).Line,
				Kind: kind,
			}
			if !isTest {
				_, production := approvedProductionListenerFiles[rel]
				_, containerOnly := approvedContainerOnlyHelperFiles[rel]
				if production || containerOnly {
					approved = append(approved, site)
					return true
				}
			}
			violations = append(violations, site)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk ordinary-test listener audit: %v", err)
	}
	sort.Slice(violations, func(i, j int) bool {
		if violations[i].File == violations[j].File {
			return violations[i].Line < violations[j].Line
		}
		return violations[i].File < violations[j].File
	})
	sort.Slice(approved, func(i, j int) bool {
		if approved[i].File == approved[j].File {
			return approved[i].Line < approved[j].Line
		}
		return approved[i].File < approved[j].File
	})
	return violations, approved
}

func auditOrdinaryHelperUsage(t *testing.T, root string, names ...string) []string {
	t.Helper()
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	var violations []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "vendor", "node_modules", ".orca":
				return filepath.SkipDir
			}
			if rel == "test/integration" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			name, ok := calledName(call)
			if !ok || !wanted[name] {
				return true
			}
			violations = append(violations, fmt.Sprintf("%s:%d calls %s", rel, fset.Position(call.Pos()).Line, name))
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk ordinary helper usage audit: %v", err)
	}
	sort.Strings(violations)
	return violations
}

func listenerImportPaths(file *ast.File) []string {
	var paths []string
	for _, spec := range file.Imports {
		if spec.Name != nil && spec.Name.Name == "." {
			paths = append(paths, strings.Trim(spec.Path.Value, "\""))
		}
	}
	return paths
}

func listenerImports(file *ast.File) map[string]string {
	imports := make(map[string]string)
	for _, spec := range file.Imports {
		path := strings.Trim(spec.Path.Value, "\"")
		name := pathpkgName(path)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == "." || name == "_" || name == "" {
			continue
		}
		imports[name] = path
	}
	return imports
}

func pathpkgName(path string) string {
	if index := strings.LastIndexByte(path, '/'); index >= 0 {
		return path[index+1:]
	}
	return path
}

func directListenerCall(imports map[string]string, dotImports []string, call *ast.CallExpr) (string, bool) {
	if ident, ok := call.Fun.(*ast.Ident); ok {
		name := ident.Name
		switch name {
		case "NewServer", "NewTLSServer", "NewUnstartedServer":
			for _, path := range dotImports {
				if pathpkgName(path) == "httptest" {
					return "httptest." + name, true
				}
			}
		}
		return "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", false
	}
	pkgPath := pkg.Name
	if imports != nil {
		resolved, ok := imports[pkg.Name]
		if !ok {
			return "", false
		}
		pkgPath = resolved
	}
	name := pathpkgName(pkgPath) + "." + sel.Sel.Name
	switch name {
	case "net.Listen", "net.ListenTCP", "net.ListenUDP", "net.ListenIP", "net.ListenUnix", "net.ListenUnixgram", "net.ListenMulticastUDP", "http.ListenAndServe", "http.ListenAndServeTLS",
		"httptest.NewServer", "httptest.NewTLSServer", "httptest.NewUnstartedServer":
		return name, true
	}
	return "", false
}
