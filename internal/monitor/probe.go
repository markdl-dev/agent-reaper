package monitor

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
)

// This is the only network-capable file in the product (test/lint
// TestNoNetworkImports). It contacts only the operator-configured loopback
// health address, which policy validated (FR-033…FR-036, research R11).

// SubjProbe is the gateway-health alert subject.
const SubjProbe = "probe"

// Probe outcomes and fixed reason categories (data-model.md ProbeResult).
const (
	ProbeOK       = "ok"
	ProbeCritical = "critical"

	ProbeReasonOK       = "ok"
	ProbeReasonStatus   = "http_status"
	ProbeReasonTimeout  = "timeout"
	ProbeReasonRefused  = "refused"
	ProbeReasonRedirect = "redirect"
	ProbeReasonError    = "error"
)

// probeBodyLimit is the most of a response body ever read (FR-035).
const probeBodyLimit = 4 << 10

// ProbeResult is one health request (data-model.md ProbeResult.address,
// .outcome, .http_status, .latency and .reason). Address and Timeout are
// display-only and never recorded. There is never a body.
type ProbeResult struct {
	Address    string  `json:"address,omitempty"`
	Timeout    float64 `json:"timeout,omitempty"` // seconds
	Outcome    string  `json:"outcome"`
	HTTPStatus int     `json:"http_status"`
	Latency    float64 `json:"latency"` // seconds
	Reason     string  `json:"reason"`
}

// Recorded is the history projection: outcome, status, latency and reason
// only (FR-036).
func (p ProbeResult) Recorded() ProbeResult {
	return ProbeResult{Outcome: p.Outcome, HTTPStatus: p.HTTPStatus, Latency: p.Latency, Reason: p.Reason}
}

var errNotLoopback = errors.New("probe address is not a loopback literal")

// loopbackDial connects only to 127.0.0.1 or ::1 given as literals: no name
// is resolved, and nothing else is ever dialled (defence in depth behind the
// policy check).
func loopbackDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errNotLoopback
	}
	ip := net.ParseIP(host)
	if ip == nil || !(ip.Equal(net.IPv4(127, 0, 0, 1)) || ip.Equal(net.IPv6loopback)) {
		return nil, errNotLoopback
	}
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

// ProbeHealth sends one GET to address with no credentials, cookies or
// authorization, ignoring proxy settings, following no redirect, within
// timeout, reading at most 4 KiB of the body and discarding it (FR-035). A
// 2xx status is ok; anything else is critical with a fixed reason.
func ProbeHealth(ctx context.Context, address string, timeout time.Duration) ProbeResult {
	res := ProbeResult{Address: address, Timeout: timeout.Seconds(), Outcome: ProbeCritical, Reason: ProbeReasonError}
	tr := &http.Transport{
		Proxy:                  nil, // never a proxy, whatever the environment says
		DialContext:            loopbackDial,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 16 << 10,
		ResponseHeaderTimeout:  timeout,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		// Return the redirect response itself; it is never followed.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return res
	}
	req.Header.Set("User-Agent", "agent-reaper")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		res.Latency = time.Since(start).Seconds()
		res.Reason = probeErrReason(err)
		return res
	}
	_, rerr := io.Copy(io.Discard, io.LimitReader(resp.Body, probeBodyLimit))
	resp.Body.Close()
	res.Latency = time.Since(start).Seconds()
	res.HTTPStatus = resp.StatusCode
	switch {
	case rerr != nil:
		// The body stalled past the timeout or broke off: not healthy,
		// whatever the status said.
		res.Reason = probeErrReason(rerr)
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		res.Outcome, res.Reason = ProbeOK, ProbeReasonOK
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		res.Reason = ProbeReasonRedirect
	default:
		res.Reason = ProbeReasonStatus
	}
	return res
}

func probeErrReason(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, errNotLoopback):
		return ProbeReasonError
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return ProbeReasonTimeout
	case errors.Is(err, syscall.ECONNREFUSED):
		return ProbeReasonRefused
	}
	return ProbeReasonError
}

// probeObservation maps a probe result to the categorical gateway-health
// subject: critical when not healthy (FR-018). It is not a host metric.
func probeObservation(p *ProbeResult) alert.Observation {
	ok := p.Outcome == ProbeOK
	return alert.Observation{Subject: SubjProbe, Readable: true, Value: p.Reason,
		Cond: alert.Conditions{Crit: !ok, CritClear: ok, WarnClear: ok}}
}
