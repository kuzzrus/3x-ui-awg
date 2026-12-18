package controller

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/clientip"
	"github.com/mhsanaei/3x-ui/v3/internal/util/wirecodec/nodepb"
	"github.com/mhsanaei/3x-ui/v3/internal/web/entity"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

// getRemoteIp is the request's client address, the identity the login limiter keys on.
func getRemoteIp(c *gin.Context) string {
	return clientip.Resolve(c.Request.RemoteAddr, c.GetHeader("X-Real-IP"), c.GetHeader("X-Forwarded-For"), trustedProxyCIDRs())
}

func isTrustedForwardedRequest(c *gin.Context) bool {
	remoteIP, ok := clientip.Parse(c.Request.RemoteAddr)
	return ok && clientip.Trusted(remoteIP, trustedProxyCIDRs())
}

func trustedProxyCIDRs() (trusted string) {
	trusted = service.DefaultTrustedProxyCIDRs
	defer func() {
		_ = recover()
	}()
	settingService := service.SettingService{}
	if value, err := settingService.GetTrustedProxyCIDRs(); err == nil && strings.TrimSpace(value) != "" {
		trusted = value
	}
	return trusted
}

// jsonMsg sends a JSON response with a message and error status.
func jsonMsg(c *gin.Context, msg string, err error) {
	jsonMsgObj(c, msg, nil, err)
}

// jsonObj sends a JSON response with an object and error status.
func jsonObj(c *gin.Context, obj any, err error) {
	jsonMsgObj(c, "", obj, err)
}

// unknownAction answers a request for an action the endpoint does not have. A switch on the action without a default
// case falls through to a success the request never earned.
func unknownAction(c *gin.Context) {
	jsonMsg(c, I18nWeb(c, "somethingWentWrong"), errors.New("unknown action"))
}

// slowActionDeadline is how long the response of a slow action may take to be written, above the longest budget of an
// action behind allowSlowAction (the wireproxy install, 8 minutes); the geodata download has none and may outlast it.
const slowActionDeadline = 10 * time.Minute

// allowSlowAction lets the handler of a route answer after the server's WriteTimeout of 30 seconds: the installs, updates
// and scans behind these routes download, run package managers and probe hosts for minutes.
func allowSlowAction(c *gin.Context) {
	_ = http.NewResponseController(deadlineWriter(c.Writer)).SetWriteDeadline(time.Now().Add(slowActionDeadline))
}

// slowUploadDeadline is how long a large upload may take to arrive, which the server's ReadTimeout of 30 seconds leaves only
// to a fast uplink; the answer may take a minute more.
const slowUploadDeadline = 15 * time.Minute

// allowSlowUpload lets the handler of a route read a large body that arrives slowly, past the server's ReadTimeout and WriteTimeout.
func allowSlowUpload(c *gin.Context) {
	deadlines := http.NewResponseController(deadlineWriter(c.Writer))
	_ = deadlines.SetReadDeadline(time.Now().Add(slowUploadDeadline))
	_ = deadlines.SetWriteDeadline(time.Now().Add(slowUploadDeadline + time.Minute))
}

// deadlineWriter finds, under the writers that middleware wrapped around the response, the one http.ResponseController can set
// a deadline on: gin-contrib/gzip's embeds gin's as a field and has no Unwrap, and the panel puts it in front of every route.
func deadlineWriter(w http.ResponseWriter) http.ResponseWriter {
	for range 8 {
		switch w.(type) {
		case interface{ SetWriteDeadline(time.Time) error }, interface{ Unwrap() http.ResponseWriter }:
			return w
		}
		v := reflect.ValueOf(w)
		if v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return w
		}
		inner := v.FieldByName("ResponseWriter")
		if !inner.IsValid() || !inner.CanInterface() {
			return w
		}
		next, ok := inner.Interface().(http.ResponseWriter)
		if !ok {
			return w
		}
		w = next
	}
	return w
}

func requestErrorContext(c *gin.Context) string {
	handler, loc := callerOutsideUtil()
	return fmt.Sprintf("[%s %s handler=%s %s]", c.Request.Method, c.Request.URL.Path, handler, loc)
}

func callerOutsideUtil() (string, string) {
	var pcs [12]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		frame, more := frames.Next()
		base := filepath.Base(frame.File)
		if base != "util.go" && base != "node_pb.go" {
			name := frame.Function
			if idx := strings.LastIndex(name, "/"); idx >= 0 {
				name = name[idx+1:]
			}
			return name, fmt.Sprintf("%s:%d", base, frame.Line)
		}
		if !more {
			break
		}
	}
	return "unknown", "unknown"
}

func formatMsgEnvelope(c *gin.Context, msg string, err error) (bool, string) {
	if err == nil {
		return true, msg
	}
	ctx := requestErrorContext(c)
	fail := I18nWeb(c, "fail")
	errStr := err.Error()
	if errStr != "" {
		logger.Warningf("%s %s %s: %v", ctx, msg, fail, err)
		return false, msg + " (" + errStr + ")"
	}
	if msg != "" {
		logger.Warningf("%s %s %s", ctx, msg, fail)
		return false, msg
	}
	out := I18nWeb(c, "somethingWentWrong")
	logger.Warningf("%s %s %s", ctx, out, fail)
	return false, out
}

// jsonMsgObj sends a JSON response with a message, object, and error status.
func jsonMsgObj(c *gin.Context, msg string, obj any, err error) {
	success, outMsg := formatMsgEnvelope(c, msg, err)
	if obj == nil && wantsProtobufResponse(c) {
		writeProtoEnvelope(c, http.StatusOK, &nodepb.Envelope{
			Success: success,
			Msg:     outMsg,
		})
		return
	}
	c.JSON(http.StatusOK, entity.Msg{
		Success: success,
		Msg:     outMsg,
		Obj:     obj,
	})
}

// pureJsonMsg sends a pure JSON message response with custom status code.
func pureJsonMsg(c *gin.Context, statusCode int, success bool, msg string) {
	c.JSON(statusCode, entity.Msg{
		Success: success,
		Msg:     msg,
	})
}

// isAjax checks if the request is an AJAX request.
func isAjax(c *gin.Context) bool {
	return c.GetHeader("X-Requested-With") == "XMLHttpRequest"
}
