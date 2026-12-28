package threatmetrix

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
	return fmt.Sprintf("threatmetrix: HTTP %d: %s", e.StatusCode, e.Message)
}

// JobError is a job that ended without a result: failed (the price is returned) or declined (not charged: a new job is a new attempt).
type JobError struct {
	ID      string
	State   string // failed or declined
	Message string
	Retry   bool
}

func (e *JobError) Error() string {
	return fmt.Sprintf("threatmetrix: job %s %s: %s", e.ID, e.State, e.Message)
}

// IsDeclined reports whether err is a job the API declined: no ThreatMetrix embed was found on the page.
func IsDeclined(err error) bool {
	var job *JobError
	return errors.As(err, &job) && job.State == StateDeclined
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

// IsScriptRequired reports whether the API does not hold the script a round named (422 script_required). Free.
func IsScriptRequired(err error) bool {
	var api *APIError
	return errors.As(err, &api) && api.StatusCode == http.StatusUnprocessableEntity && strings.Contains(api.Message, "script_required")
}
