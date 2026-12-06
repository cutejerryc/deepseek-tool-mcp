package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cutejerryc/deepseek-tool-mcp/internal/deepseek"
)

func TestErrorHint(t *testing.T) {
	tests := []struct {
		name string
		tool string
		err  error
		want string
	}{
		{
			name: "fetch 403 suggests local fetching",
			tool: fetchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusForbidden},
			want: "The Fetch service refused this URL; use local fetching instead.",
		},
		{
			name: "other tool 403 says do not retry unchanged",
			tool: searchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusForbidden},
			want: "The request was refused; do not retry it unchanged.",
		},
		{
			name: "fetch 404 suggests local fetching",
			tool: fetchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusNotFound},
			want: "The Fetch service could not get usable content for this URL (unreachable, blocked, or not extractable); use local fetching instead.",
		},
		{
			name: "search 404 has no hint",
			tool: searchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusNotFound},
			want: "",
		},
		{
			name: "401 mentions the API key",
			tool: fetchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusUnauthorized},
			want: "Check DEEPSEEK_API_KEY: it is missing, invalid, or revoked.",
		},
		{
			name: "402 suggests topping up",
			tool: searchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusPaymentRequired},
			want: "DeepSeek balance is insufficient; top up the account.",
		},
		{
			name: "429 suggests waiting",
			tool: fetchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusTooManyRequests},
			want: "Rate limit reached (account level or per target domain); wait before retrying.",
		},
		{
			name: "500 reports unavailability",
			tool: searchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusInternalServerError},
			want: "DeepSeek is unavailable; it was already retried. Retry later.",
		},
		{
			name: "502 reports unavailability",
			tool: fetchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusBadGateway},
			want: "DeepSeek is unavailable; it was already retried. Retry later.",
		},
		{
			name: "503 reports unavailability",
			tool: fetchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusServiceUnavailable},
			want: "DeepSeek is unavailable; it was already retried. Retry later.",
		},
		{
			// 501 is not retried, so the hint must not claim that it was.
			name: "501 reports unavailability without a retry claim",
			tool: searchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusNotImplemented},
			want: "DeepSeek is unavailable; retry later.",
		},
		{
			name: "505 reports unavailability without a retry claim",
			tool: fetchToolName,
			err:  &deepseek.APIError{StatusCode: http.StatusHTTPVersionNotSupported},
			want: "DeepSeek is unavailable; retry later.",
		},
		{
			// The client wraps retry failures; the hint must survive the wrap.
			name: "wrapped 500 keeps the hint",
			tool: searchToolName,
			err:  fmt.Errorf("DeepSeek request failed after 3 attempt(s): %w", &deepseek.APIError{StatusCode: http.StatusInternalServerError}),
			want: "DeepSeek is unavailable; it was already retried. Retry later.",
		},
		{
			name: "deadline suggests raising the timeout",
			tool: fetchToolName,
			err:  context.DeadlineExceeded,
			want: "Raise DEEPSEEK_TIMEOUT_SECONDS or retry.",
		},
		{
			name: "plain error has no hint",
			tool: fetchToolName,
			err:  errors.New("plain"),
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := errorHint(tt.tool, tt.err); got != tt.want {
				t.Errorf("errorHint(%q, %v) = %q, want %q", tt.tool, tt.err, got, tt.want)
			}
		})
	}
}

func TestToolFailureBoundsMessage(t *testing.T) {
	const hint = "DeepSeek is unavailable; it was already retried. Retry later."
	apiErr := &deepseek.APIError{StatusCode: http.StatusInternalServerError, Message: strings.Repeat("错", 1000)}

	text := toolFailure(fetchToolName, apiErr).Error()
	if !strings.HasPrefix(text, "deepseek_fetch failed: DeepSeek API returned HTTP 500") {
		t.Errorf("text does not start with the tool prefix and status: %q", text)
	}
	if !strings.HasSuffix(text, ". "+hint) {
		t.Errorf("text does not end with the complete hint: %q", text)
	}
	if !utf8.ValidString(text) {
		t.Error("text is not valid UTF-8")
	}
	body := strings.TrimSuffix(strings.TrimPrefix(text, "deepseek_fetch failed: "), ". "+hint)
	if len(body) > maxErrorBytes {
		t.Errorf("error body = %d bytes, want at most %d", len(body), maxErrorBytes)
	}
	if !strings.HasPrefix(body, "DeepSeek API returned HTTP 500") {
		t.Errorf("error body lost the API error prefix: %q", body)
	}

	plain := toolFailure(fetchToolName, errors.New("plain"))
	if got, want := plain.Error(), "deepseek_fetch failed: plain"; got != want {
		t.Errorf("toolFailure without a hint = %q, want %q", got, want)
	}
}
