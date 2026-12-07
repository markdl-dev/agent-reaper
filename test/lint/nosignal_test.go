// Package lint holds static safety checks over the product source. They parse
// every non-test Go file and fail when a side-effect surface appears outside
// the packages allowed to own it (constitution I, V; spec FR-023, FR-046).
package lint

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// signalAllowed lists files (repo-relative) that may call a kill function:
// only the graceful-stop signaller, which itself refuses pids <= 1 and any
// signal other than SIGTERM in this build.
var signalAllowed = map[string]bool{"internal/execute/signal_unix.go": true}

// execAllowed lists files that may use os/exec, with the selectors they may use
// ("*" = any). Product code runs external programs only through the trusted
// read-only helper runner.
var execAllowed = map[string]map[string]bool{
	"internal/proc/helper_darwin.go": {"*": true},
	"internal/doctor/doctor.go":      {"LookPath": true},
}

// startAllowed lists the one file that may start a process directly (not
// through os/exec): doctor's bounded privacy check re-executes this program,
// never another binary, and never signals it.
var startAllowed = map[string]bool{"internal/proc/self_unix.go": true}

// lockAllowedDir may call file-locking functions; nothing else may lock or
// probe any file.
const lockAllowedDir = "internal/state/"

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

type file struct {
	rel  string
	ast  *ast.File
	fset *token.FileSet
}

func productFiles(t *testing.T) []file {
	t.Helper()
	root := repoRoot(t)
	var out []file
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch {
			case strings.HasPrefix(d.Name(), "."), rel == "test", rel == "specs", rel == "docs",
				strings.HasPrefix(rel, "internal/testfixture"):
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		out = append(out, file{rel: rel, ast: f, fset: fset})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 10 {
		t.Fatalf("only %d product files found; walker broken", len(out))
	}
	return out
}

// importName maps an import path to the local name used in the file.
func importNames(f *ast.File) map[string]string {
	m := map[string]string{}
	for _, im := range f.Imports {
		path, _ := strconv.Unquote(im.Path.Value)
		name := filepath.Base(path)
		if im.Name != nil {
			name = im.Name.Name
		}
		m[name] = path
	}
	return m
}

func TestNoSignallingOutsideAllowedFiles(t *testing.T) {
	for _, f := range productFiles(t) {
		names := importNames(f.ast)
		ast.Inspect(f.ast, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pos := f.fset.Position(sel.Pos())
			if id, ok := sel.X.(*ast.Ident); ok {
				pkg := names[id.Name]
				switch {
				case (pkg == "syscall" || pkg == "golang.org/x/sys/unix") && strings.HasPrefix(sel.Sel.Name, "Kill"),
					pkg == "golang.org/x/sys/unix" && (sel.Sel.Name == "Tgkill" || sel.Sel.Name == "PidfdSendSignal"),
					pkg == "os" && sel.Sel.Name == "FindProcess":
					if !signalAllowed[f.rel] {
						t.Errorf("%s:%d: %s.%s is not allowed outside %v", f.rel, pos.Line, id.Name, sel.Sel.Name, keys(signalAllowed))
					}
				}
			}
			// (*os.Process).Kill / .Signal reached through a .Process field.
			if inner, ok := sel.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "Process" &&
				(sel.Sel.Name == "Kill" || sel.Sel.Name == "Signal") {
				t.Errorf("%s:%d: Process.%s is not allowed in product code", f.rel, pos.Line, sel.Sel.Name)
			}
			return true
		})
	}
}

// netAllowed lists the only files that may import a network package, and
// which ones (spec 003 FR-033…FR-036, research R11): the loopback probe
// client, the policy parser that validates its address by parsing only, and
// the dashboard's listener and HTTP-facing files (spec 004 research R11). No
// dashboard file may hold an outbound client (TestDashboardHasNoOutboundClient).
var netAllowed = map[string]map[string]bool{
	"internal/monitor/probe.go":    {"net": true, "net/http": true},
	"internal/policy/monitor.go":   {"net/url": true, "net/netip": true},
	"internal/dashboard/listen.go": {"net": true, "net/netip": true},
	"internal/dashboard/server.go": {"net/http": true},
	"internal/dashboard/guard.go":  {"net/http": true},
	"internal/dashboard/pages.go":  {"net/http": true},
}

// networkViolations lists every import of net or net/... outside netAllowed.
func networkViolations(files []file) []string {
	var out []string
	for _, f := range files {
		for _, im := range f.ast.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			if (path == "net" || strings.HasPrefix(path, "net/")) && !netAllowed[f.rel][path] {
				out = append(out, f.rel+" imports "+path)
			}
		}
	}
	return out
}

func TestNoNetworkImports(t *testing.T) {
	for _, v := range networkViolations(productFiles(t)) {
		t.Errorf("%s; only the loopback probe may access the network (FR-033, FR-046)", v)
	}
}

// The amended guard still rejects network imports in any other file, and
// any other network package in the two allowed files.
func TestNoNetworkImportsSelfTest(t *testing.T) {
	plant := func(rel, src string) file {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return file{rel: rel, ast: f, fset: fset}
	}
	files := []file{
		plant("internal/monitor/probe.go", "package monitor\nimport (\n_ \"net\"\n_ \"net/http\"\n)\n"),
		plant("internal/policy/monitor.go", "package policy\nimport (\n_ \"net/url\"\n_ \"net/netip\"\n)\n"),
		plant("internal/monitor/collector.go", "package monitor\nimport _ \"net\"\n"),
		plant("internal/monitor/probe_extra.go", "package monitor\nimport _ \"net/http\"\n"),
		plant("internal/policy/policy.go", "package policy\nimport _ \"net/url\"\n"),
		plant("internal/monitor/probe.go", "package monitor\nimport _ \"net/smtp\"\n"),
		plant("internal/policy/monitor.go", "package policy\nimport n \"net/http\"\nvar _ = n.Get\n"),
		plant("internal/cli/x.go", "package cli\nimport _ \"net/http/httptest\"\n"),
		plant("internal/dashboard/listen.go", "package dashboard\nimport (\n_ \"net\"\n_ \"net/netip\"\n)\n"),
		plant("internal/dashboard/server.go", "package dashboard\nimport _ \"net/http\"\n"),
		plant("internal/dashboard/auth.go", "package dashboard\nimport _ \"net/http\"\n"),
		plant("internal/dashboard/data.go", "package dashboard\nimport _ \"net\"\n"),
		plant("internal/dashboard/server.go", "package dashboard\nimport _ \"net\"\n"),
		plant("internal/dashboard/listen.go", "package dashboard\nimport _ \"net/http\"\n"),
	}
	got := networkViolations(files)
	want := []string{
		"internal/monitor/collector.go imports net",
		"internal/monitor/probe_extra.go imports net/http",
		"internal/policy/policy.go imports net/url",
		"internal/monitor/probe.go imports net/smtp",
		"internal/policy/monitor.go imports net/http",
		"internal/cli/x.go imports net/http/httptest",
		"internal/dashboard/auth.go imports net/http",
		"internal/dashboard/data.go imports net",
		"internal/dashboard/server.go imports net",
		"internal/dashboard/listen.go imports net/http",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("violations =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// outboundSelectors are the package members that open an outbound connection
// or build a client for one.
var outboundSelectors = map[string]map[string]bool{
	"net/http": {"Client": true, "Get": true, "Post": true, "PostForm": true, "Head": true,
		"NewRequest": true, "NewRequestWithContext": true, "DefaultClient": true, "DefaultTransport": true, "Transport": true},
	"net": {"Dial": true, "DialTimeout": true, "DialTCP": true, "DialUDP": true, "DialIP": true, "DialUnix": true, "Dialer": true},
}

// outboundViolations lists outbound-client uses in dashboard product files
// (spec 004 FR-006): the dashboard only listens; it never connects out.
func outboundViolations(files []file) []string {
	var out []string
	for _, f := range files {
		if !strings.HasPrefix(f.rel, "internal/dashboard/") {
			continue
		}
		names := importNames(f.ast)
		ast.Inspect(f.ast, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && outboundSelectors[names[id.Name]][sel.Sel.Name] {
				out = append(out, f.rel+": "+names[id.Name]+"."+sel.Sel.Name)
			}
			return true
		})
	}
	return out
}

func TestDashboardHasNoOutboundClient(t *testing.T) {
	for _, v := range outboundViolations(productFiles(t)) {
		t.Errorf("%s; the dashboard must not open outbound connections (spec 004 FR-006)", v)
	}
}

// The outbound guard catches planted clients and dialers, including through a
// renamed import, and ignores files outside the dashboard.
func TestDashboardHasNoOutboundClientSelfTest(t *testing.T) {
	plant := func(rel, src string) file {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return file{rel: rel, ast: f, fset: fset}
	}
	files := []file{
		plant("internal/dashboard/pages.go", "package dashboard\nimport \"net/http\"\nvar c = &http.Client{}\nfunc f() { http.Get(\"x\") }\n"),
		plant("internal/dashboard/listen.go", "package dashboard\nimport n \"net\"\nfunc g() { n.Dial(\"tcp\", \"x\") }\n"),
		plant("internal/dashboard/server.go", "package dashboard\nimport \"net/http\"\nvar s = http.Server{}\n"),
		plant("internal/monitor/probe.go", "package monitor\nimport \"net/http\"\nvar c = http.Client{}\n"),
	}
	got := outboundViolations(files)
	want := []string{
		"internal/dashboard/pages.go: net/http.Client",
		"internal/dashboard/pages.go: net/http.Get",
		"internal/dashboard/listen.go: net.Dial",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("violations =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Spec 004 FR-021, FR-046, research R9: dashboard page and authentication
// code never takes or probes the state lock. Only the start-up token write
// (auth.go) takes it, through state.Dir.Lock.
func TestDashboardNeverProbesTheStateLock(t *testing.T) {
	for _, f := range productFiles(t) {
		if !strings.HasPrefix(f.rel, "internal/dashboard/") {
			continue
		}
		ast.Inspect(f.ast, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch {
			case sel.Sel.Name == "LockHeld":
				t.Errorf("%s:%d: dashboard code must not probe the state lock", f.rel, f.fset.Position(sel.Pos()).Line)
			case sel.Sel.Name == "Lock" && f.rel != "internal/dashboard/auth.go" && !isMutex(sel.X):
				t.Errorf("%s:%d: only the token write (auth.go) may take the state lock", f.rel, f.fset.Position(sel.Pos()).Line)
			}
			return true
		})
	}
}

// isMutex reports whether x names an in-memory mutex field ("mu" or "x.mu").
func isMutex(x ast.Expr) bool {
	switch v := x.(type) {
	case *ast.Ident:
		return v.Name == "mu"
	case *ast.SelectorExpr:
		return v.Sel.Name == "mu"
	}
	return false
}

func TestExecOnlyThroughTrustedHelpers(t *testing.T) {
	for _, f := range productFiles(t) {
		names := importNames(f.ast)
		local := ""
		for n, p := range names {
			if p == "os/exec" {
				local = n
			}
		}
		if local == "" {
			continue
		}
		allowed, ok := execAllowed[f.rel]
		if !ok {
			t.Errorf("%s imports os/exec; external programs run only via the trusted helper runner (FR-046)", f.rel)
			continue
		}
		ast.Inspect(f.ast, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == local && !allowed["*"] && !allowed[sel.Sel.Name] {
				t.Errorf("%s:%d: exec.%s is not allowed here", f.rel, f.fset.Position(sel.Pos()).Line, sel.Sel.Name)
			}
			return true
		})
	}
}

// Starting a process without os/exec (os.StartProcess, syscall.ForkExec,
// syscall.Exec, syscall.StartProcess) would bypass the trusted helper runner.
func TestDirectProcessStartOnlyInAllowedFile(t *testing.T) {
	for _, f := range productFiles(t) {
		names := importNames(f.ast)
		ast.Inspect(f.ast, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			pkg, name := names[id.Name], sel.Sel.Name
			direct := (pkg == "os" && name == "StartProcess") ||
				((pkg == "syscall" || pkg == "golang.org/x/sys/unix") && (name == "ForkExec" || name == "Exec" || name == "StartProcess"))
			if direct && !startAllowed[f.rel] {
				t.Errorf("%s:%d: %s.%s is not allowed outside %v", f.rel, f.fset.Position(sel.Pos()).Line, id.Name, name, keys(startAllowed))
			}
			return true
		})
	}
}

func TestFileLockingOnlyInStatePackage(t *testing.T) {
	for _, f := range productFiles(t) {
		if strings.HasPrefix(f.rel, lockAllowedDir) {
			continue
		}
		names := importNames(f.ast)
		ast.Inspect(f.ast, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok {
				pkg := names[id.Name]
				if (pkg == "syscall" || pkg == "golang.org/x/sys/unix") &&
					(sel.Sel.Name == "Flock" || sel.Sel.Name == "FcntlFlock" || strings.HasPrefix(sel.Sel.Name, "F_SETLK") || strings.HasPrefix(sel.Sel.Name, "F_OFD")) {
					t.Errorf("%s:%d: file locking outside %s (FR-023)", f.rel, f.fset.Position(sel.Pos()).Line, lockAllowedDir)
				}
			}
			return true
		})
	}
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// The one allowed signaller never passes a computed or non-positive pid
// without its guard: check that it still refuses pid <= 1 before calling kill.
func TestSignallerGuardPresent(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "internal/execute/signal_unix.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	guard := strings.Index(src, "if pid <= 1")
	kill := strings.Index(src, "unix.Kill(")
	allow := strings.Index(src, "sig != syscall.SIGTERM && sig != syscall.SIGKILL")
	if guard < 0 || kill < 0 || guard > kill || allow < 0 || allow > kill {
		t.Fatal("signal_unix.go must refuse pid <= 1 and any signal other than SIGTERM/SIGKILL before unix.Kill")
	}
}
