// dropConn is unexported; showing that it closes the connection needs package access.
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

// TestEngine_DropConnDisposesContexts tests that dropping a connection to a live shared Chrome closes the
// socket, so Chrome disposes the DisposeOnDetach contexts created on it
func TestEngine_DropConnDisposesContexts(t *testing.T) {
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

	e.dropConn(dropped)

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

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("index.html")
	require.NoError(t, err)
	_, err = f.Write([]byte(`<html><body>never signals</body></html>`))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	reader, err := zpt.NewZptReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err)
	job := NewRenderJob(reader, uuid.New())
	job.IndexFile = "index.html"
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
