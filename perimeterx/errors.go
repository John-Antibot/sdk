package perimeterx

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
	return fmt.Sprintf("perimeterx: HTTP %d: %s", e.StatusCode, e.Message)
}

func apiStatus(err error, status int) bool {
	var api *APIError
	return errors.As(err, &api) && api.StatusCode == status
}

// IsInsufficientBalance reports a 402: the balance is below the price.
func IsInsufficientBalance(err error) bool { return apiStatus(err, http.StatusPaymentRequired) }

// IsSiteNotApproved reports a 403: the site is not approved for your key.
func IsSiteNotApproved(err error) bool { return apiStatus(err, http.StatusForbidden) }

// IsRateLimited reports a 429: wait, then try again.
func IsRateLimited(err error) bool { return apiStatus(err, http.StatusTooManyRequests) }

// IsBadRequest reports a 400: the input was refused, a field or the script.
func IsBadRequest(err error) bool { return apiStatus(err, http.StatusBadRequest) }

// IsNotAvailable reports a 501: PerimeterX is not available on the API you call.
func IsNotAvailable(err error) bool { return apiStatus(err, http.StatusNotImplemented) }

// IsScriptRequired reports whether the API does not hold the script a round named (422 script_required). Free. Sensor and Captcha
// already answer it once, by sending Script.
func IsScriptRequired(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.StatusCode == http.StatusUnprocessableEntity && strings.Contains(api.Message, "script_required")
}
