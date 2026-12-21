// Package wire defines Shiori's Connect procedures and application errors.
package wire

import (
	"errors"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	common "github.com/3arc-dev/shiori/internal/gen/shiori/common/v1"
)

// A resource limit can be hit either before or after executing a mutation.
// Preserve the application error independently of its transport code.
func Failure(reason, message string) *connect.Error {
	code := connect.CodeInternal
	switch reason {
	case "invalid_params", "invalid_request", "invalid":
		code = connect.CodeInvalidArgument
	case "not_found":
		code = connect.CodeNotFound
	case "cursor_expired":
		code = connect.CodeOutOfRange
	case "conflict":
		code = connect.CodeAborted
	case "capacity", "quota_exhausted", "request_too_large", "response_too_large":
		code = connect.CodeResourceExhausted
	case "unavailable", "remote_disabled":
		code = connect.CodeUnavailable
	case "denied", "forbidden", "permission_denied", "read_only":
		code = connect.CodePermissionDenied
	case "unauthorized":
		code = connect.CodeUnauthenticated
	case "method_not_found":
		code = connect.CodeUnimplemented
	}
	failure := connect.NewError(code, message)
	if detail, err := connectproto.NewErrorDetail(&common.ErrorDetail{Reason: reason}); err == nil {
		return failure.WithDetail(detail)
	}
	return failure
}

func Reason(err error) string {
	var failure *connect.Error
	if !errors.As(err, &failure) {
		return ""
	}
	for _, detail := range failure.Details() {
		msg, err := connectproto.UnmarshalErrorDetail(detail)
		if d, ok := msg.(*common.ErrorDetail); err == nil && ok {
			return d.Reason
		}
	}
	return ""
}
