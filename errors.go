package satsio

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Known error_code values.
const (
	CodeAPIKeyInvalid            = 3201 // key missing, unknown or deleted
	CodeSignatureInvalid         = 3202
	CodeTimestampInvalid         = 3203 // X-TIMESTAMP missing or outside the recv window
	CodeIPNotAllowed             = 3204
	CodePermissionDenied         = 3205
	CodeDuplicateWithdrawID      = 5006 // client_withdraw_id already used
	CodeWithdrawUnconfirmed      = 6102 // the withdrawal may have gone through; see Withdraw
	CodeWithdrawFeeChanged       = 6103 // expected_fee is stale; estimate again
	CodeInvalidRequest           = 1505 // a parameter or the body is missing or not valid
	CodeTooManyRequests          = 1003 // rate limit, or too many open streams; see RetryAfter
	CodeOrderNotFound            = 2002 // no such order on this account
	CodeMarketNotFound           = 2212 // symbol is not a listed market
	CodeRateLimitUnavailable     = 3106 // the rate limit can't be checked; try again later
	CodeWithdrawPriceUnavailable = 5002 // the daily limit can't be checked; try again
)

// APIError is a non-2xx response from the API.
type APIError struct {
	StatusCode int
	Code       int // error_code from the body; 0 if the body had none
	Message    string
	RequestID  string
	RetryAfter time.Duration // from the Retry-After header, if any
	// Details is extra JSON some errors carry, e.g. CodeWithdrawFeeChanged
	// sends {"expected_fee": ..., "current_fee": ...}.
	Details json.RawMessage
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("satsio: http %d", e.StatusCode)
	if e.Code != 0 {
		s += fmt.Sprintf(" code %d", e.Code)
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	if e.RequestID != "" {
		s += " (request_id " + e.RequestID + ")"
	}
	return s
}

// IsRateLimited reports whether err is a 429. Wait RetryAfter before retrying.
func IsRateLimited(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.StatusCode == http.StatusTooManyRequests
}

// IsDuplicateWithdraw reports whether a withdrawal was refused because its
// client_withdraw_id was already used in the last 24 hours. The earlier
// request may have gone through or been refused: check WithdrawHistory.
func IsDuplicateWithdraw(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Code == CodeDuplicateWithdrawID
}

func newAPIError(resp *http.Response, body []byte) *APIError {
	e := &APIError{StatusCode: resp.StatusCode}
	var parsed struct {
		ErrorCode int             `json:"error_code"`
		Message   string          `json:"message"`
		RequestID string          `json:"request_id"`
		Details   json.RawMessage `json:"details"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		e.Code, e.Message, e.RequestID, e.Details = parsed.ErrorCode, parsed.Message, parsed.RequestID, parsed.Details
	}
	if e.Message == "" && e.Code == 0 {
		e.Message = strings.TrimSpace(string(body)) // not our JSON, e.g. a gateway error page
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
		e.RetryAfter = time.Duration(s) * time.Second
	}
	return e
}
