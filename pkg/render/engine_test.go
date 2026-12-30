// dropConn is unexported; showing that it closes the connection needs package access.
package render

import (
	"context"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"github.com/oddbit-project/blueprint/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"zipreport-server/pkg/monitor"
)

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
	e := NewEngine(context.Background(), 2, 23900, monitor.NewMetrics(), log.New("test"))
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
