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

func TestNoNetworkImports(t *testing.T) {
	for _, f := range productFiles(t) {
		for _, im := range f.ast.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			if path == "net" || strings.HasPrefix(path, "net/") {
				t.Errorf("%s imports %s; this feature must not access the network (FR-046)", f.rel, path)
			}
		}
	}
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
