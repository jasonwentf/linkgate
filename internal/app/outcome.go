package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
)

// RequestOutcome describes transport evidence, not application success. In
// particular, a complete upstream error response is still response_received.
type RequestOutcome string

const (
	outcomeLocalRejected       RequestOutcome = "local_rejected"
	outcomeConnectFailed       RequestOutcome = "connect_failed"
	outcomeResultUnknown       RequestOutcome = "result_unknown"
	outcomeResponseInterrupted RequestOutcome = "response_interrupted"
	outcomeResponseReceived    RequestOutcome = "response_received"
	outcomeClientCanceled      RequestOutcome = "client_canceled" // events only
)

// Value type so stats snapshots and config-generation copies share no mutable
// outcome map. Zero fields are absent; old or unclassified counts stay in Count.
type requestOutcomeCounts struct {
	LocalRejected       uint64 `json:"local_rejected,omitempty"`
	ConnectFailed       uint64 `json:"connect_failed,omitempty"`
	ResultUnknown       uint64 `json:"result_unknown,omitempty"`
	ResponseInterrupted uint64 `json:"response_interrupted,omitempty"`
	ResponseReceived    uint64 `json:"response_received,omitempty"`
}

func (c *requestOutcomeCounts) record(outcome RequestOutcome) {
	switch outcome {
	case outcomeLocalRejected:
		c.LocalRejected++
	case outcomeConnectFailed:
		c.ConnectFailed++
	case outcomeResultUnknown:
		c.ResultUnknown++
	case outcomeResponseInterrupted:
		c.ResponseInterrupted++
	case outcomeResponseReceived:
		c.ResponseReceived++
	}
}

const resultUnknownMessage = "没有收到上游响应，处理结果未知。请先确认结果，不要直接重发"

var errUploadIdle = errors.New("upload made no progress")

func attemptFailureMessage(outcome RequestOutcome, detail string) string {
	switch outcome {
	case outcomeResultUnknown:
		return resultUnknownMessage + "。原因：" + detail
	case outcomeConnectFailed:
		return "连接未建立: " + detail
	default:
		return "本地未能转发请求: " + detail
	}
}

// Request errors can contain response bytes, a relative URI, or user-supplied
// header names. Emit only fixed diagnostics; redacting full URLs isn't enough.
func requestErrorDetail(err error) string {
	if err == nil {
		return "unknown error"
	}
	if reason := certificateErrorReason(err); reason != "" {
		return certificateErrorSummary(reason)
	}
	if summary := networkErrorSummary(err); summary != "" {
		return summary
	}
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected EOF"
	case errors.Is(err, io.EOF):
		return "EOF"
	case errors.Is(err, errUploadIdle):
		return "upload made no progress"
	case errors.Is(err, context.Canceled):
		return "context canceled"
	}
	switch err.Error() {
	case "net/http: timeout awaiting response headers", "http2: timeout awaiting response headers":
		return "timeout awaiting response headers"
	case "net/http: TLS handshake timeout":
		return "TLS handshake timeout"
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return "i/o timeout"
	}
	return "request transport error"
}

func writeProxyError(w http.ResponseWriter, group, upstream string, outcome RequestOutcome, detail string) {
	kind := "linkgate_local_rejected"
	switch outcome {
	case outcomeConnectFailed:
		kind = "linkgate_upstream_unreachable"
	case outcomeResultUnknown:
		kind = "linkgate_upstream_result_unknown"
	}
	body := struct {
		Error struct {
			Type     string         `json:"type"`
			Group    string         `json:"group"`
			Upstream string         `json:"upstream"`
			Message  string         `json:"message"`
			Outcome  RequestOutcome `json:"outcome"`
		} `json:"error"`
	}{}
	body.Error.Type, body.Error.Group, body.Error.Upstream = kind, group, upstream
	body.Error.Message, body.Error.Outcome = attemptFailureMessage(outcome, detail), outcome
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusBadGateway)
	_ = json.NewEncoder(w).Encode(body)
}
