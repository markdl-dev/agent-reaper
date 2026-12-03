// Command healthz is the verifier's loopback HTTP fixture for the gateway
// probe. It listens on 127.0.0.1 at a free port, answers /healthz with 200 and
// /readyz with 503 (anything else 404), and logs each request's method, path
// and sorted header names, never header values. It exits after --ttl or on
// SIGTERM. Built by verify-reaper launch; used only by verify-reaper fixture.
package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func main() {
	pidfile := flag.String("pidfile", "", "file to write the pid to")
	portfile := flag.String("portfile", "", "file to write the port to")
	logfile := flag.String("log", "", "request log (method, path, header names)")
	ttl := flag.Duration("ttl", 10*time.Minute, "exit after this long")
	flag.Parse()
	if *pidfile == "" || *portfile == "" || *logfile == "" {
		fmt.Fprintln(os.Stderr, "healthz: --pidfile, --portfile and --log are required")
		os.Exit(2)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthz:", err)
		os.Exit(1)
	}
	lf, err := os.OpenFile(*logfile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthz:", err)
		os.Exit(1)
	}
	var mu sync.Mutex
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		names := make([]string, 0, len(r.Header))
		for k := range r.Header {
			names = append(names, k)
		}
		sort.Strings(names)
		code := http.StatusNotFound
		switch r.URL.Path {
		case "/healthz":
			code = http.StatusOK
		case "/readyz":
			code = http.StatusServiceUnavailable
		}
		mu.Lock()
		fmt.Fprintf(lf, "%s %s %d headers=%s\n", r.Method, r.URL.Path, code, strings.Join(names, ","))
		mu.Unlock()
		w.WriteHeader(code)
		fmt.Fprintln(w, http.StatusText(code))
	})
	port := ln.Addr().(*net.TCPAddr).Port
	// Port first, then pid: the helper waits for the pid file.
	if err := os.WriteFile(*portfile, []byte(strconv.Itoa(port)+"\n"), 0o600); err != nil {
		os.Exit(1)
	}
	if err := os.WriteFile(*pidfile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		os.Exit(1)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	select {
	case <-sig:
	case <-time.After(*ttl):
	}
	_ = srv.Close()
}
