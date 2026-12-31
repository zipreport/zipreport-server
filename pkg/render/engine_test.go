// SPDX-License-Identifier: MIT

// These tests drop, hang and inspect the engine's Chrome connections, which needs package access.
package render

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"github.com/google/uuid"
	"github.com/oddbit-project/blueprint/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"zipreport-server/pkg/egress"
	"zipreport-server/pkg/monitor"
	"zipreport-server/pkg/zpt"
)

// monitor.NewMetrics registers its collectors globally, so it can run only once per test binary
var testMetrics = sync.OnceValue(monitor.NewMetrics)

func hasContext(b *rod.Browser, id proto.BrowserBrowserContextID) (bool, error) {
	res, err := proto.TargetGetBrowserContexts{}.Call(b)
	if err != nil {
		return false, err
	}
	for _, c := range res.BrowserContextIDs {
		if c == id {
			return true, nil
		}
	}
	return false, nil
}

func newTestJob(t *testing.T, html string) *Job {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("index.html")
	require.NoError(t, err)
	_, err = f.Write([]byte(html))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	reader, err := zpt.NewZptReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	job := NewRenderJob(reader, uuid.New())
	job.IndexFile = "index.html"
	return job
}

// TestEngine_DiscardDisposesContexts tests that discarding a connection to a live shared Chrome closes the
// socket, so Chrome disposes the DisposeOnDetach contexts created on it
func TestEngine_DiscardDisposesContexts(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Chrome")
	}
	if !needsNoSandbox() {
		t.Skip("shared-launcher mode only applies in containers and CI")
	}
	e := NewEngine(context.Background(), 2, 23900, testMetrics(), log.New("test"))
	defer e.Shutdown()

	observer, err := e.GetBrowser()
	require.NoError(t, err)
	defer e.BrowserPool.Put(observer)
	dropped, err := e.GetBrowser()
	require.NoError(t, err)
	defer e.BrowserPool.Put(nil)

	res, err := proto.TargetCreateBrowserContext{DisposeOnDetach: true}.Call(dropped)
	require.NoError(t, err)
	found, err := hasContext(observer, res.BrowserContextID)
	require.NoError(t, err)
	require.True(t, found, "context must exist before the drop")

	e.discardBrowser(dropped)

	assert.Eventually(t, func() bool {
		found, err := hasContext(observer, res.BrowserContextID)
		return err == nil && !found
	}, 5*time.Second, 50*time.Millisecond, "context must be gone once its connection is dropped")
}

// TestEngine_DiscardedBrowserProxyOutlivesConnection tests that a job whose browser connection was dropped keeps
// its proxy port, in deny-all mode, while Chrome may still be disposing the job's context
func TestEngine_DiscardedBrowserProxyOutlivesConnection(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Chrome")
	}
	if !needsNoSandbox() {
		t.Skip("shared-launcher mode only applies in containers and CI")
	}
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer target.Close()
	rule, err := egress.ParseRule(target.Listener.Addr().String())
	require.NoError(t, err)

	e := NewEngine(context.Background(), 2, 23950, testMetrics(), log.New("test"))
	defer e.Shutdown()
	e.SetEgressPolicy(egress.Policy{Allow: []egress.Rule{rule}})
	proxyAddrs := make(chan string, 1)
	e.SetContextProxy(func(addr string) string {
		proxyAddrs <- addr
		return "http://" + addr
	})

	// holds one pool slot, so the job gets the other connection
	observer, err := e.GetBrowser()
	require.NoError(t, err)
	defer e.BrowserPool.Put(observer)

	job := newTestJob(t, `<html><body>never signals</body></html>`)
	job.UseJSEvent = true
	job.JobTimeoutS = 3

	done := make(chan *JobResult, 1)
	go func() { done <- e.RenderJob(job) }()

	var proxyAddr string
	select {
	case proxyAddr = <-proxyAddrs:
	case <-time.After(10 * time.Second):
		t.Fatal("job created no browser context")
	}
	require.Eventually(t, func() bool {
		res, err := proto.TargetGetTargets{}.Call(observer)
		if err != nil {
			return false
		}
		for _, i := range res.TargetInfos {
			if strings.HasSuffix(i.URL, "/index.html") {
				return true
			}
		}
		return false
	}, 2*time.Second, 20*time.Millisecond, "job page must be loading")

	transport := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: proxyAddr}), DisableKeepAlives: true}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	status := func() int {
		res, err := client.Get(target.URL)
		if !assert.NoError(t, err, "proxy must still accept connections") {
			return 0
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	require.Equal(t, http.StatusOK, status(), "the policy must allow the target")

	tunnel, err := net.DialTimeout("tcp", proxyAddr, 2*time.Second)
	require.NoError(t, err)
	defer func() { _ = tunnel.Close() }()
	require.NoError(t, tunnel.SetDeadline(time.Now().Add(2*time.Second)))
	host := target.Listener.Addr().String()
	_, err = io.WriteString(tunnel, "CONNECT "+host+" HTTP/1.1\r\nHost: "+host+"\r\n\r\n")
	require.NoError(t, err)
	tunnelReader := bufio.NewReader(tunnel)
	reply, err := http.ReadResponse(tunnelReader, &http.Request{Method: http.MethodConnect})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, reply.StatusCode, "tunnel to the allowed target")

	var dropped *rod.Browser
	e.conns.Range(func(k, _ any) bool {
		if b := k.(*rod.Browser); b != observer {
			dropped = b
		}
		return true
	})
	require.NotNil(t, dropped)
	e.dropConn(dropped)

	select {
	case res := <-done:
		require.False(t, res.Success)
	case <-time.After(10 * time.Second):
		t.Fatal("job did not finish")
	}

	require.NoError(t, tunnel.SetReadDeadline(time.Now().Add(500*time.Millisecond)))
	_, err = tunnelReader.ReadByte()
	assert.True(t, errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET),
		"open tunnel must be cut at once, read returned: %v", err)
	assert.Equal(t, http.StatusForbidden, status(), "request after the job")
	assert.Eventually(t, func() bool {
		c, err := net.DialTimeout("tcp", proxyAddr, time.Second)
		if err != nil {
			return true
		}
		_ = c.Close()
		return false
	}, 3*time.Second, 50*time.Millisecond, "proxy must close after the grace period")
}

// TestEngine_HungBrowserFreesSlot tests that a Chrome that stops answering without exiting fails jobs in time, is
// not relaunched, and serves jobs again once it answers
func TestEngine_HungBrowserFreesSlot(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Chrome")
	}
	if !needsNoSandbox() {
		t.Skip("shared-launcher mode only applies in containers and CI")
	}
	e := NewEngine(context.Background(), 1, 24000, testMetrics(), log.New("test"))
	defer e.Shutdown()
	e.connectTimeout = 4 * time.Second
	chrome := e.launcherURL
	pid := e.sharedLauncher.PID()

	render := func(timeoutS int) *JobResult {
		job := newTestJob(t, `<html><body>x</body></html>`)
		job.JobTimeoutS = timeoutS
		done := make(chan *JobResult, 1)
		go func() { done <- e.RenderJob(job) }()
		select {
		case res := <-done:
			return res
		case <-time.After(20 * time.Second):
			t.Fatal("job outlived its timeout")
			return nil
		}
	}
	require.True(t, render(30).Success, "warm-up render")

	require.NoError(t, syscall.Kill(pid, syscall.SIGSTOP))
	defer func() { _ = syscall.Kill(pid, syscall.SIGCONT) }()
	// the pooled connection is slow, not dead, so this job waits for its own deadline
	require.ErrorIs(t, render(4).Error, ErrJobTimeout)
	// that connection was discarded, so this job has to connect
	require.ErrorIs(t, render(30).Error, errConnectTimeout)
	require.Equal(t, chrome, e.launcherURL, "a Chrome that only hangs must not be relaunched")

	require.NoError(t, syscall.Kill(pid, syscall.SIGCONT))
	res := render(30)
	require.True(t, res.Success, "render after Chrome resumed: %v", res.Error)

	b, err := e.GetBrowser()
	require.NoError(t, err)
	e.BrowserPool.Put(b)
	time.Sleep(e.connectTimeout + 500*time.Millisecond)
	same, err := e.GetBrowser()
	require.NoError(t, err)
	defer e.BrowserPool.Put(same)
	assert.Same(t, b, same, "a pooled connection must outlive the connect timeout")
}

// TestEngine_ConnectTimeoutDoesNotRelaunch tests both ways a hung Chrome shows up: it accepts the connection and never
// answers, or its accept queue is full and the dial itself times out
func TestEngine_ConnectTimeoutDoesNotRelaunch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("relies on how Linux handles a full accept queue")
	}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	require.NoError(t, err)
	defer func() { _ = syscall.Close(fd) }()
	require.NoError(t, syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}))
	require.NoError(t, syscall.Listen(fd, 0)) // never accepts
	sa, err := syscall.Getsockname(fd)
	require.NoError(t, err)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(sa.(*syscall.SockaddrInet4).Port))

	e := &Engine{ctx: context.Background(), launcherURL: "ws://" + addr, connectTimeout: 300 * time.Millisecond, logger: log.New("test"), metrics: testMetrics(), browserBin: "/nonexistent"}
	connect := func() error {
		done := make(chan error, 1)
		go func() { _, err := e.connectBrowser(); done <- err }()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			return errors.New("connect blocked")
		}
	}
	require.ErrorIs(t, connect(), errConnectTimeout, "silent peer")

	full := false
	for i := 0; i < 10 && !full; i++ {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if full = err != nil; !full {
			defer func() { _ = c.Close() }()
		}
	}
	require.True(t, full, "accept queue must fill up")
	require.ErrorIs(t, connect(), errConnectTimeout, "full accept queue")
}

// TestEngine_ShutdownWithHungBrowser tests that a Chrome that does not answer cannot block Shutdown
func TestEngine_ShutdownWithHungBrowser(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Chrome")
	}
	if !needsNoSandbox() {
		t.Skip("shared-launcher mode only applies in containers and CI")
	}
	e := NewEngine(context.Background(), 1, 24050, testMetrics(), log.New("test"))
	pid := e.sharedLauncher.PID()
	// a warm server has idle connections in its pool, and Shutdown closes those first
	b, err := e.GetBrowser()
	require.NoError(t, err)
	e.BrowserPool.Put(b)
	require.NoError(t, syscall.Kill(pid, syscall.SIGSTOP))
	defer func() { _ = syscall.Kill(pid, syscall.SIGCONT) }()

	done := make(chan struct{})
	go func() { defer close(done); e.Shutdown() }()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("Shutdown blocked on a hung Chrome")
	}
	assert.Eventually(t, func() bool {
		return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	}, 2*time.Second, 50*time.Millisecond, "the hung Chrome must be killed")
}

// TestEngine_JobEndedBeforeContextKeepsBrowser tests that a job that ends while it waits for a browser returns that
// browser to the pool, so the next job finds it warm
func TestEngine_JobEndedBeforeContextKeepsBrowser(t *testing.T) {
	if testing.Short() {
		t.Skip("needs Chrome")
	}
	e := NewEngine(context.Background(), 1, 24100, testMetrics(), log.New("test"))
	defer e.Shutdown()
	b, err := e.GetBrowser()
	require.NoError(t, err)
	e.BrowserPool.Put(b)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// called after the job has its browser and before it creates its context
	e.SetContextProxy(func(addr string) string {
		cancel()
		time.Sleep(100 * time.Millisecond) // the job's context is cancelled from another goroutine
		return "http://" + addr
	})
	job := newTestJob(t, `<html><body>x</body></html>`)
	job.Ctx = ctx
	require.ErrorIs(t, e.RenderJob(job).Error, ErrJobCancelled)

	after, err := e.GetBrowser()
	require.NoError(t, err)
	defer e.BrowserPool.Put(after)
	assert.Same(t, b, after, "the healthy browser must stay in the pool")
}
