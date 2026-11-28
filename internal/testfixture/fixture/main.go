// Command fixture is a disposable test process used only by agent-reaper's own
// tests. Every mode exits on its own after --ttl so nothing can leak.
//
// Modes:
//
//	sleep            sleep until TTL
//	busy             spin a CPU core until TTL
//	tree             spawn one `sleep` child, then sleep
//	orphan           spawn a child (--child mode), write its pid to --pidfile, exit
//	parent           spawn a child (--child mode), write its pid to --pidfile, stay alive
//
// Any arguments after `--` are ignored; tests use them as decoy command-line text.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"
)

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
	_ = fs.Parse(os.Args[2:])
	deadline := time.Now().Add(*ttl)

	switch mode {
	case "sleep":
		time.Sleep(time.Until(deadline))
	case "busy":
		for time.Now().Before(deadline) {
			for i := 0; i < 1_000_000; i++ {
				_ = i * i
			}
		}
	case "tree":
		c := spawn("sleep", time.Until(deadline), fs.Args()...)
		time.Sleep(time.Until(deadline))
		_ = c.Process.Kill()
	case "orphan", "parent":
		c := spawnExe(*childExe, *child, time.Until(deadline), fs.Args()...)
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

func spawn(mode string, ttl time.Duration, decoys ...string) *exec.Cmd {
	return spawnExe("", mode, ttl, decoys...)
}

func spawnExe(exe, mode string, ttl time.Duration, decoys ...string) *exec.Cmd {
	self := exe
	if self == "" {
		var err error
		if self, err = os.Executable(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	args := []string{mode, "--ttl", ttl.String()}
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
