// SPDX-License-Identifier: MIT

package apiserver

import (
	"errors"
	"io"
	"math"
	"strconv"
	"zipreport-server/pkg/render"
	"zipreport-server/pkg/zpt"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	// form fields - render
	ParamReport       = "report"            // report file
	ParamIndexFile    = "script"            // main script (str)
	ParamPageSize     = "page_size"         // page size (str)
	ParamMarginStyle  = "margins"           // margin style (str)
	ParamMarginLeft   = "margin_left"       // left margin in inches (str)
	ParamMarginRight  = "margin_right"      // right margin in inches (str)
	ParamMarginTop    = "margin_top"        // top margin in inches (str)
	ParamMarginBottom = "margin_bottom"     // bottom margin in inches (str)
	ParamLandscape    = "landscape"         // page orientation (bool)
	ParamSettlingTime = "settling_time"     // job settling time, in milliseconds (int)
	ParamJobTimeout   = "timeout_job"       // job timeout, in seconds(int)
	ParamJsTimeout    = "timeout_js"        // js event timeout, in seconds(int)
	ParamJsEvent      = "js_event"          // usage of js triggered event (bool)
	IgnoreSslErr      = "ignore_ssl_errors" // ignore ssl errors (bool)
	ParamCSSPageSize  = "css_page_size"     // the document's @page size and margins win (bool)
)

var errInvalidPageSize = errors.New("invalid page size")
var errInvalidMarginStyle = errors.New("invalid margin style")
var errInvalidMarginValue = errors.New("invalid margin value")

/**
 * naive needle in <set>, for small sets
 * Returns true if needle exists in list
 */
func strExists(needle string, list []string) bool {
	for _, b := range list {
		if b == needle {
			return true
		}
	}
	return false
}

func optionalIntValue(ctx *gin.Context, name string, defaultValue int) int {
	if v, exists := ctx.GetPostForm(name); !exists {
		return defaultValue
	} else {
		// if exists but its not valid int, return default value
		if r, err := strconv.Atoi(v); err != nil {
			return defaultValue
		} else {
			return r
		}
	}
}

func optionalBoolValue(ctx *gin.Context, name string, defaultValue bool) bool {
	v, exists := ctx.GetPostForm(name)
	if !exists {
		return defaultValue
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return defaultValue
	}
	return b
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func strFloatValue(ctx *gin.Context, name string, defaultValue float64) (float64, error) {
	if v, exists := ctx.GetPostForm(name); !exists {
		return defaultValue, nil
	} else {
		f, err := strconv.ParseFloat(v, 64)
		if err == nil && (math.IsNaN(f) || math.IsInf(f, 0)) {
			return 0, errInvalidMarginValue
		}
		return f, err
	}
}

/**
 * Assemble render.Job() from Request
 * To simplify implementation of optional fields and validation of specific values,
 * Bind() is not used
 */
func buildRenderJob(c *gin.Context, reqId uuid.UUID) (*render.Job, io.Closer, error) {
	// validate zpt stream
	report, rptinfo, err := c.Request.FormFile(ParamReport)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (*render.Job, io.Closer, error) {
		_ = report.Close()
		return nil, nil, err
	}
	// build render job
	reader, err := zpt.NewZptReader(report, rptinfo.Size)
	if err != nil {
		return fail(err)
	}
	job := render.NewRenderJob(reader, reqId)
	job.Ctx = c.Request.Context()

	// validate page size
	job.PageSize = c.Request.PostFormValue(ParamPageSize)
	if !strExists(job.PageSize, render.ValidPageSizes) {
		return fail(errInvalidPageSize)
	}
	// validate margin style
	job.MarginStyle = c.Request.PostFormValue(ParamMarginStyle)
	if !strExists(job.MarginStyle, render.ValidMarginStyle) {
		return fail(errInvalidMarginStyle)
	}
	job.MarginLeft, err = strFloatValue(c, ParamMarginLeft, 0)
	if err != nil || job.MarginLeft < 0 {
		return fail(errInvalidMarginValue)
	}

	job.MarginRight, err = strFloatValue(c, ParamMarginRight, 0)
	if err != nil || job.MarginRight < 0 {
		return fail(errInvalidMarginValue)
	}
	job.MarginTop, err = strFloatValue(c, ParamMarginTop, 0)
	if err != nil || job.MarginTop < 0 {
		return fail(errInvalidMarginValue)
	}
	job.MarginBottom, err = strFloatValue(c, ParamMarginBottom, 0)
	if err != nil || job.MarginBottom < 0 {
		return fail(errInvalidMarginValue)
	}

	// validate main script
	job.IndexFile = c.Request.PostFormValue(ParamIndexFile)
	if len(job.IndexFile) == 0 {
		job.IndexFile = zpt.DefaultScriptName
	}

	job.Landscape = optionalBoolValue(c, ParamLandscape, false)

	// Chrome rejects margins that consume the oriented page; refuse before rendering
	if job.MarginStyle == render.MarginCustom {
		o := job.ToPDFOptions()
		w, h := *o.PaperWidth, *o.PaperHeight
		if job.Landscape {
			w, h = h, w
		}
		if job.MarginLeft+job.MarginRight > w || job.MarginTop+job.MarginBottom > h {
			return fail(errInvalidMarginValue)
		}
	}
	job.JobSettlingTimeMs = clampInt(optionalIntValue(c, ParamSettlingTime, render.JobDefaultSettlingTime), 0, render.JobMaxSettlingTime)
	job.JobTimeoutS = clampInt(optionalIntValue(c, ParamJobTimeout, render.JobDefaultTimeout), 1, render.JobMaxTimeout)
	job.JsTimeoutS = clampInt(optionalIntValue(c, ParamJsTimeout, render.JobDefaultJsTimeout), 1, render.JobMaxJsTimeout)
	job.UseJSEvent = optionalBoolValue(c, ParamJsEvent, false)
	job.IgnoreSSLErrors = optionalBoolValue(c, IgnoreSslErr, false)
	job.CSSPageSize = optionalBoolValue(c, ParamCSSPageSize, false)

	return job, report, nil
}
