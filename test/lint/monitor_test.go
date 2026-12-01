package lint

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// monitorDirs are the F03 monitoring packages. Inside them only the history
// pruner may delete, and nothing may rename or truncate (spec FR-001, FR-002;
// research R8, R14).
var monitorDirs = []string{"internal/monitor/", "internal/alert/", "internal/history/"}

// deleteAllowed lists the only monitoring file that may delete a file: the
// pruner, which removes the tool's own expired history segments.
var deleteAllowed = map[string]bool{"internal/history/prune.go": true}

func inMonitorDirs(rel string) bool {
	for _, d := range monitorDirs {
		if strings.HasPrefix(rel, d) {
			return true
		}
	}
	return false
}

// monitorViolations returns the deletion, rename and truncation calls in f
// that the monitoring rules forbid.
func monitorViolations(f file) []string {
	names := importNames(f.ast)
	var out []string
	ast.Inspect(f.ast, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		line := f.fset.Position(sel.Pos()).Line
		name := sel.Sel.Name
		if id, ok := sel.X.(*ast.Ident); ok {
			pkg := names[id.Name]
			sys := pkg == "syscall" || pkg == "golang.org/x/sys/unix"
			switch {
			case (pkg == "os" && (name == "Remove" || name == "RemoveAll")) ||
				(sys && (name == "Unlink" || name == "Unlinkat" || name == "Rmdir")):
				if !deleteAllowed[f.rel] {
					out = append(out, f.rel+": "+id.Name+"."+name+" (delete) at line "+itoa(line))
				}
			case (pkg == "os" && (name == "Rename" || name == "Truncate")) ||
				(sys && (strings.HasPrefix(name, "Rename") || name == "Truncate" || name == "Ftruncate")):
				out = append(out, f.rel+": "+id.Name+"."+name+" (rename/truncate) at line "+itoa(line))
			case pkg == "" && name == "Truncate": // method on a local value, e.g. (*os.File).Truncate
				out = append(out, f.rel+": "+id.Name+".Truncate (truncate) at line "+itoa(line))
			}
			return true
		}
		// (*os.File).Truncate on any receiver expression.
		if name == "Truncate" {
			out = append(out, f.rel+": .Truncate (truncate) at line "+itoa(line))
		}
		return true
	})
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestMonitoringWritesAreAppendOnly(t *testing.T) {
	for _, f := range productFiles(t) {
		if !inMonitorDirs(f.rel) {
			continue
		}
		for _, v := range monitorViolations(f) {
			t.Errorf("%s: monitoring code may only append; deletion is allowed only in %v", v, keys(deleteAllowed))
		}
	}
}

// The guard itself must catch planted violations.
func TestMonitoringGuardSelfTest(t *testing.T) {
	src := `package history
import ("os"; "golang.org/x/sys/unix")
func bad(f *os.File) {
	_ = os.Remove("x")
	_ = os.Rename("a", "b")
	_ = unix.Unlinkat(3, "x", 0)
	_ = f.Truncate(0)
}`
	fset := token.NewFileSet()
	a, err := parser.ParseFile(fset, "bad.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	got := monitorViolations(file{rel: "internal/history/store.go", ast: a, fset: fset})
	if len(got) != 4 {
		t.Fatalf("violations = %v, want 4", got)
	}
	got = monitorViolations(file{rel: "internal/history/prune.go", ast: a, fset: fset})
	if len(got) != 2 { // deletes allowed in prune.go; rename and truncate never
		t.Fatalf("prune.go violations = %v, want 2 (rename, truncate)", got)
	}
}

// H25 / spec FR-003: no product code invokes desktop or OS notifications.
// External programs run only from files allowed to use os/exec (execAllowed,
// enforced by TestExecOnlyThroughTrustedHelpers), so those files must not name
// a notification tool. Other files may mention such names (for example to
// recognise a running process).
var notificationMarkers = []string{"osascript", "terminal-notifier", "display notification", "NSUserNotification", "UNUserNotificationCenter"}

func notificationHits(f file) []string {
	var out []string
	ast.Inspect(f.ast, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		for _, m := range notificationMarkers {
			if strings.Contains(lit.Value, m) {
				out = append(out, f.rel+": string literal mentions "+m+" at line "+itoa(f.fset.Position(lit.Pos()).Line))
			}
		}
		return true
	})
	return out
}

func TestNoDesktopNotifications(t *testing.T) {
	for _, f := range productFiles(t) {
		if _, ok := execAllowed[f.rel]; !ok {
			continue
		}
		for _, h := range notificationHits(f) {
			t.Errorf("%s: desktop/OS notifications are not allowed (H25)", h)
		}
	}
	src := `package x
const c = "/usr/bin/osascript"`
	fset := token.NewFileSet()
	a, err := parser.ParseFile(fset, "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	if len(notificationHits(file{rel: "internal/x/x.go", ast: a, fset: fset})) != 1 {
		t.Fatal("notification guard self-test failed")
	}
}
