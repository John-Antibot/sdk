package perimeterx

import (
	"errors"
	"fmt"
	"net/http"
)

// APIError is a non-2xx reply of the API; Message is its error text.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("perimeterx: HTTP %d: %s", e.StatusCode, e.Message)
}

// JobError is a job that ended without a result: failed (the price is returned) or declined.
type JobError struct {
	ID      string
	State   string
	Message string
	Retry   bool
}

func (e *JobError) Error() string {
	return fmt.Sprintf("perimeterx: job %s %s: %s", e.ID, e.State, e.Message)
}

// IsDeclined reports whether err is a job the site declined; a new job is a new attempt.
func IsDeclined(err error) bool {
	var job *JobError
	return errors.As(err, &job) && job.State == StateDeclined
}

func apiStatus(err error, status int) bool {
	var api *APIError
	return errors.As(err, &api) && api.StatusCode == status
}

// IsInsufficientBalance reports a 402: the balance is below the price.
func IsInsufficientBalance(err error) bool { return apiStatus(err, http.StatusPaymentRequired) }

// IsSiteNotApproved reports a 403: the site is not approved for your key.
func IsSiteNotApproved(err error) bool { return apiStatus(err, http.StatusForbidden) }

// IsRateLimited reports a 429 from the API.
func IsRateLimited(err error) bool { return apiStatus(err, http.StatusTooManyRequests) }

// IsBadRequest reports a 400: the input was refused (the proxy, the user agent, a field).
func IsBadRequest(err error) bool { return apiStatus(err, http.StatusBadRequest) }

// IsNotAvailable reports a 501: PerimeterX is not available on the API you call.
func IsNotAvailable(err error) bool { return apiStatus(err, http.StatusNotImplemented) }
