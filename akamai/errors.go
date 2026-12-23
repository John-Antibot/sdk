package akamai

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
	return fmt.Sprintf("akamai: HTTP %d: %s", e.StatusCode, e.Message)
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

// IsScriptRequired reports 422 script_required: the API does not hold the script the call named. It is not charged. A call
// with Script set is sent again by the client, so this is left only for calls without it.
func IsScriptRequired(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.StatusCode == http.StatusUnprocessableEntity && strings.Contains(api.Message, "script_required")
}
