package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/deepseek"
)

// toolFailure wraps an upstream error as "<tool> failed: <bounded error>" plus
// an actionable hint when one exists. Only the error body is bounded; the hint
// is always complete.
func toolFailure(tool string, err error) error {
	body := boundedError(err)
	if hint := errorHint(tool, err); hint != "" {
		return fmt.Errorf("%s failed: %s. %s", tool, body, hint)
	}
	return fmt.Errorf("%s failed: %s", tool, body)
}

// boundedError returns err.Error() capped at maxErrorBytes without splitting a
// UTF-8 character.
func boundedError(err error) string {
	return truncateBytes(err.Error(), maxErrorBytes)
}

// errorHint returns the actionable hint for an upstream DeepSeek error, or ""
// when the error needs no extra guidance.
func errorHint(tool string, err error) string {
	var apiErr *deepseek.APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.StatusCode == http.StatusUnauthorized:
			return "Check DEEPSEEK_API_KEY: it is missing, invalid, or revoked."
		case apiErr.StatusCode == http.StatusPaymentRequired:
			return "DeepSeek balance is insufficient; top up the account."
		case apiErr.StatusCode == http.StatusForbidden && tool == fetchToolName:
			return "The Fetch service refused this URL; use local fetching instead."
		case apiErr.StatusCode == http.StatusForbidden:
			return "The request was refused; do not retry it unchanged."
		case apiErr.StatusCode == http.StatusNotFound && tool == fetchToolName:
			return "The Fetch service could not get usable content for this URL (unreachable, blocked, or not extractable); use local fetching instead."
		case apiErr.StatusCode == http.StatusTooManyRequests:
			return "Rate limit reached (account level or per target domain); wait before retrying."
		case apiErr.StatusCode == http.StatusInternalServerError,
			apiErr.StatusCode == http.StatusBadGateway,
			apiErr.StatusCode == http.StatusServiceUnavailable,
			apiErr.StatusCode == http.StatusGatewayTimeout:
			// These are the 5xx statuses the client retries (see isRetryable).
			return "DeepSeek is unavailable; it was already retried. Retry later."
		case apiErr.StatusCode >= http.StatusInternalServerError && apiErr.StatusCode <= 599:
			return "DeepSeek is unavailable; retry later."
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "Raise DEEPSEEK_TIMEOUT_SECONDS or retry."
	}
	return ""
}
