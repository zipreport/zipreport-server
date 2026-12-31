// SPDX-License-Identifier: MIT

package apiserver

import (
	"errors"
	"net/http"
	"time"
	"zipreport-server/pkg/monitor"
	"zipreport-server/pkg/render"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/oddbit-project/blueprint/log"
	httplog "github.com/oddbit-project/blueprint/provider/httpserver/log"
)

// MaxUploadBytes caps the size of a render request body to bound memory/disk
// usage from oversized or malicious uploads.
const MaxUploadBytes = 128 << 20 // 128 MiB

func renderAction(g *gin.Context, e *render.Engine, m *monitor.Metrics, writeTimeout time.Duration) {
	// cap request body size
	g.Request.Body = http.MaxBytesReader(g.Writer, g.Request.Body, MaxUploadBytes)

	// validate requestId
	// Note: reqId may be supplied as an external header, make sure it is not abused
	reqId, err := uuid.Parse(g.GetHeader(httplog.HeaderRequestID))
	if err != nil {
		reqId, _ = uuid.NewRandom()
	}
	logger := log.FromContext(g)

	m.TotalOps.Inc() // update metrics
	job, closer, err := buildRenderJob(g, reqId)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			logger.Warn("request body too large", log.KV{"reqId": reqId, "limit": tooLarge.Limit})
			errTooLarge(g)
			return
		}
		logger.Error(err, "error building render job", log.KV{"reqId": reqId})
		errBadRequest(g, "error building render job")
		return
	}
	defer func() { _ = closer.Close() }()

	// the server's WriteTimeout started at header read and also covered the upload;
	// from here the response must only wait for the job
	rc := http.NewResponseController(g.Writer)
	if err := rc.SetWriteDeadline(time.Now().Add(job.Timeout() + writeTimeout)); err != nil {
		logger.Warn("cannot extend write deadline", log.KV{"reqId": reqId, "error": err.Error()})
	}

	result := e.RenderJob(job)
	if !result.Success {
		m.FailedOps.Inc() // update metrics
		logger.Error(result.Error, "error generating pdf", log.KV{"reqId": reqId})
		errServerError(g)
		return
	}
	m.ConversionTime.Observe(result.ElapsedTime)

	// write pdf to output
	g.Writer.Header().Set("Content-Type", "application/pdf")
	_, err = g.Writer.Write(result.Output)
	if err != nil {
		logger.Error(err, "error writing pdf to api response", log.KV{"reqId": reqId})
		m.FailedOps.Inc()
		g.Render(http.StatusInternalServerError, nil)
		return
	} else {
		m.SuccessOps.Inc()
	}
}
