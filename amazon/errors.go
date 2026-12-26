package amazon

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// APIError is a non-2xx reply of the API; Message is its error text.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("amazon: HTTP %d: %s", e.StatusCode, e.Message)
}

func apiStatus(err error, status int) bool {
	var api *APIError
	return errors.As(err, &api) && api.StatusCode == status
}

func IsInsufficientBalance(err error) bool { return apiStatus(err, http.StatusPaymentRequired) }
func IsSiteNotApproved(err error) bool     { return apiStatus(err, http.StatusForbidden) }
func IsRateLimited(err error) bool         { return apiStatus(err, http.StatusTooManyRequests) }
func IsBadRequest(err error) bool          { return apiStatus(err, http.StatusBadRequest) }
func IsNotAvailable(err error) bool        { return apiStatus(err, http.StatusNotImplemented) }

func unprocessable(err error, code string) bool {
	var api *APIError
	return errors.As(err, &api) && api.StatusCode == http.StatusUnprocessableEntity && strings.Contains(api.Message, code)
}

// IsScriptRequired reports 422 script_required: the API does not hold the script the call named. It is not charged. A call
// with Script set is sent again by the client, so this is left only for calls without it.
func IsScriptRequired(err error) bool { return unprocessable(err, "script_required") }

// IsScriptUnsupported reports 422 script_unsupported: the API cannot read the script, which Amazon has changed. It is not
// charged. Do not send it again.
func IsScriptUnsupported(err error) bool { return unprocessable(err, "script_unsupported") }

// IsChallengeUnsupported reports 422 challenge_unsupported: Amazon asked for a kind of challenge the API does not answer. It is
// not charged.
func IsChallengeUnsupported(err error) bool { return unprocessable(err, "challenge_unsupported") }
