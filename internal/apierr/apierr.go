// Package apierr maps the errors the deploy Manager and the Cookbook return to the HTTP status the endpoint and the
// control socket answer with. One rule for both surfaces: a client sees the same status for the same failure whether
// it calls the endpoint or the CLI.
package apierr

import (
	"errors"
	"net/http"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fit"
)

// Status returns the status for err and the Retry-After value, if any, and whether err is one of the mapped errors.
// An unmapped error returns ok false, so each surface keeps its own default: the endpoint answers a failed start with
// 503 and a retry hint, control with 500.
func Status(err error) (status int, retryAfter string, ok bool) {
	switch {
	case errors.Is(err, cookbook.ErrNoRecipe): // deploy.ErrUnknownModel is this error
		return http.StatusNotFound, "", true
	case errors.Is(err, cookbook.ErrAmbiguous):
		return http.StatusBadRequest, "", true
	case errors.Is(err, deploy.ErrHeld), errors.Is(err, deploy.ErrNoRoom), errors.Is(err, deploy.ErrImageRefused), errors.Is(err, fit.ErrNotInstalled):
		// Waiting adds no RAM, installs nothing and releases held cards: no Retry-After.
		//
		// 409 stays, though the OpenAI and Anthropic SDKs retry a 409 twice by default (openai-python and
		// anthropic-sdk-python _base_client._should_retry; Anthropic's "Retries" doc lists 408, 409, 429 and 5xx).
		// Both obey the non-standard header x-should-retry, which wins over the status, so the endpoint adds
		// "x-should-retry: false" to every 409 and the SDKs surface it at once. The alternatives retry too (503, 429) or
		// say the wrong thing (400/422 blame the request, which is valid; the Host's state is what conflicts with it),
		// and the control socket and the CLI read the same 409.
		return http.StatusConflict, "", true
	case deploy.IsCardDown(err):
		// A lost card, or a driver that does not work, comes back only with a Host reboot: no Retry-After.
		return http.StatusServiceUnavailable, "", true
	default:
		return 0, "", false
	}
}
