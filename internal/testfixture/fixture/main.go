// Command fixture is a disposable test process used only by agent-reaper's own
// tests. Every mode exits on its own after --ttl so nothing can leak.
//
// Modes:
//
//	sleep            sleep until TTL
//	busy             spin a CPU core until TTL
//	flip             alternate busy and idle every --period until TTL
//	hog              hold --rss-mib MiB of resident memory, then sleep (--spin: spin instead)
//	log-signals      sleep; requires --siglog
//	tree             spawn --children `sleep` children (default 1), then sleep
//	ignore-term      sleep; TERM is logged (with --siglog) and ignored
//	exec-on          sleep until --trigger exists, then exec --exec-as in place
//	                 (same pid and start time, different program) running
//	                 log-signals with the same --siglog
//	fork-on          sleep until --trigger exists, then spawn one `sleep` child
//	orphan           spawn a child (--child mode), write its pid to --pidfile, exit
//	parent           spawn a child (--child mode), write its pid to --pidfile, stay alive
//	files            hold --n open descriptors on unlinked temporary files, then sleep
//	alloc            touch --n MiB of resident memory, then sleep
//
// hog and alloc keep their memory resident: it is filled with random bytes
// and every page is touched again every 200 ms. Memory written once and left
// alone is compressed or reclaimed under memory pressure (observed: a
// 160 MiB hog fell to 3 MiB resident within seconds during a full race test
// run), which made runaway-threshold tests fail intermittently.
//
// With --ready <path>, files and alloc create that file once their resources
// are held.
//
// With --siglog <path>, every mode appends the name of each received catchable
// signal to that file (flushed) before acting on it; TERM, INT, HUP and QUIT
// then end the process. --child-arg passes extra flags to the child of
// orphan/parent. Any arguments after `--` are ignored; tests use them as decoy
// command-line text.
package main

import (
	crand "crypto/rand"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

var catchable = []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: fixture <mode> [flags] [-- decoys...]")
		os.Exit(2)
	}
	mode := os.Args[1]
	fs := flag.NewFlagSet(mode, flag.ExitOnError)
	ttl := fs.Duration("ttl", 120*time.Second, "self-exit after this duration")
	pidfile := fs.String("pidfile", "", "write child pid here")
	child := fs.String("child", "sleep", "child mode for orphan/parent")
	childExe := fs.String("child-exe", "", "executable for the child (default: this binary)")
	siglog := fs.String("siglog", "", "append received signal names to this file")
	period := fs.Duration("period", time.Second, "flip period")
	rssMiB := fs.Int("rss-mib", 64, "resident memory to hold in hog mode")
	children := fs.Int("children", 1, "number of children in tree mode")
	spinHog := fs.Bool("spin", false, "hog mode: also spin a CPU core")
	trigger := fs.String("trigger", "", "exec-on/fork-on: act when this file exists")
	execAs := fs.String("exec-as", "", "exec-on: program to exec in place")
	n := fs.Int("n", 0, "files: descriptors to hold; alloc: MiB to touch")
	ready := fs.String("ready", "", "files/alloc: create this file once resources are held")
	var childArgs multi
	fs.Var(&childArgs, "child-arg", "extra flag for the child (repeatable)")
	_ = fs.Parse(os.Args[2:])
	deadline := time.Now().Add(*ttl)

	if *siglog != "" {
		startSignalLog(*siglog, mode == "ignore-term")
	} else if mode == "log-signals" {
		fmt.Fprintln(os.Stderr, "log-signals requires --siglog")
		os.Exit(2)
	}
	if mode == "ignore-term" && *siglog == "" {
		signal.Ignore(syscall.SIGTERM)
	}

	if (mode == "files" || mode == "alloc") && *n <= 0 {
		fmt.Fprintln(os.Stderr, mode, "requires --n > 0")
		os.Exit(2)
	}

	switch mode {
	case "sleep", "log-signals", "ignore-term":
		time.Sleep(time.Until(deadline))
	case "exec-on", "fork-on":
		if *trigger == "" {
			fmt.Fprintln(os.Stderr, mode, "requires --trigger")
			os.Exit(2)
		}
		for time.Now().Before(deadline) {
			if _, err := os.Stat(*trigger); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if mode == "exec-on" {
			args := []string{filepath.Base(*execAs), "sleep", "--ttl", time.Until(deadline).String()}
			if *siglog != "" {
				args = []string{filepath.Base(*execAs), "log-signals", "--ttl", time.Until(deadline).String(), "--siglog", *siglog}
			}
			if err := syscall.Exec(*execAs, args, os.Environ()); err != nil {
				fmt.Fprintln(os.Stderr, "exec:", err)
				os.Exit(1)
			}
		}
		c := spawnExe("", "sleep", time.Until(deadline), nil)
		time.Sleep(time.Until(deadline))
		_ = c.Process.Kill()
	case "busy":
		spin(deadline)
	case "flip":
		for time.Now().Before(deadline) {
			spin(minTime(time.Now().Add(*period), deadline))
			time.Sleep(minDur(*period, time.Until(deadline)))
		}
	case "hog":
		hold := holdResident(*rssMiB, deadline)
		if *spinHog {
			spin(deadline)
		} else {
			time.Sleep(time.Until(deadline))
		}
		_ = hold[len(hold)-1]
	case "files":
		var held []*os.File
		for i := 0; i < *n; i++ {
			f, err := os.CreateTemp("", "ar-fixture-")
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			_ = os.Remove(f.Name()) // the descriptor stays open; nothing is left behind
			held = append(held, f)
		}
		markReady(*ready)
		time.Sleep(time.Until(deadline))
		for _, f := range held {
			_ = f.Close()
		}
	case "alloc":
		hold := holdResident(*n, deadline)
		markReady(*ready)
		time.Sleep(time.Until(deadline))
		_ = hold[len(hold)-1]
	case "tree":
		var cs []*exec.Cmd
		for i := 0; i < *children; i++ {
			cs = append(cs, spawnExe("", "sleep", time.Until(deadline), nil, fs.Args()...))
		}
		time.Sleep(time.Until(deadline))
		for _, c := range cs {
			_ = c.Process.Kill()
		}
	case "orphan", "parent":
		c := spawnExe(*childExe, *child, time.Until(deadline), childArgs, fs.Args()...)
		if *pidfile != "" {
			tmp := *pidfile + ".tmp"
			if err := os.WriteFile(tmp, []byte(strconv.Itoa(c.Process.Pid)), 0o600); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			if err := os.Rename(tmp, *pidfile); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		if mode == "parent" {
			time.Sleep(time.Until(deadline))
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", mode)
		os.Exit(2)
	}
}

// markReady creates path (when set) to tell the test the resources are held.
func markReady(path string) {
	if path == "" {
		return
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// holdResident allocates mib MiB of random (incompressible) bytes and keeps
// every page resident until the deadline by touching each one again every
// 200 ms. The touch writes one byte per 4 KiB, a negligible CPU cost, so an
// idle fixture stays idle.
func holdResident(mib int, until time.Time) []byte {
	hold := make([]byte, mib<<20)
	if _, err := crand.Read(hold); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	go func() {
		for time.Now().Before(until) {
			time.Sleep(200 * time.Millisecond)
			for i := 0; i < len(hold); i += 4096 {
				hold[i]++
			}
		}
	}()
	return hold
}

func spin(until time.Time) {
	for time.Now().Before(until) {
		for i := 0; i < 1_000_000; i++ {
			_ = i * i
		}
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	if b < 0 {
		return 0
	}
	return b
}

// startSignalLog records each catchable signal before acting on it; with
// ignoreTerm, TERM is recorded but does not end the process.
func startSignalLog(path string, ignoreTerm bool) {
	ch := make(chan os.Signal, 8)
	signal.Notify(ch, catchable...)
	go func() {
		for s := range ch {
			name := strings.TrimPrefix(strings.ToUpper(s.String()), "SIG")
			if sig, ok := s.(syscall.Signal); ok {
				name = signalName(sig)
			}
			if f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600); err == nil {
				_, _ = f.WriteString(name + "\n")
				_ = f.Sync()
				_ = f.Close()
			}
			switch s {
			case syscall.SIGTERM:
				if !ignoreTerm {
					os.Exit(0)
				}
			case syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT:
				os.Exit(0)
			}
		}
	}()
}

func signalName(s syscall.Signal) string {
	switch s {
	case syscall.SIGTERM:
		return "TERM"
	case syscall.SIGINT:
		return "INT"
	case syscall.SIGHUP:
		return "HUP"
	case syscall.SIGQUIT:
		return "QUIT"
	case syscall.SIGUSR1:
		return "USR1"
	case syscall.SIGUSR2:
		return "USR2"
	}
	return strconv.Itoa(int(s))
}

func spawnExe(exe, mode string, ttl time.Duration, extra []string, decoys ...string) *exec.Cmd {
	self := exe
	if self == "" {
		var err error
		if self, err = os.Executable(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	args := append([]string{mode, "--ttl", ttl.String()}, extra...)
	if len(decoys) > 0 {
		args = append(append(args, "--"), decoys...)
	}
	c := exec.Command(self, args...)
	c.Env = os.Environ()
	if err := c.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	return c
}
