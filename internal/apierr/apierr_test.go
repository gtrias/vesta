package apierr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/fit"
)

func TestStatusMapsSharedErrors(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{deploy.ErrNoRoom, http.StatusConflict},
		{fit.ErrNotInstalled, http.StatusConflict},
		{deploy.ErrHeld, http.StatusConflict},
		{fmt.Errorf("start x: %w", deploy.ErrImageRefused), http.StatusConflict},
		{fmt.Errorf("start big: gpu-lost (%w)", deploy.ErrGPULost), http.StatusServiceUnavailable},
		{fmt.Errorf("start big: gpu-unusable (%w)", deploy.ErrGPUUnusable), http.StatusServiceUnavailable},
		{fmt.Errorf("start big: needs 55 GiB RAM (%w)", deploy.ErrNoRoom), http.StatusConflict},
		{cookbook.ErrNoRecipe, http.StatusNotFound},
		{deploy.ErrUnknownModel, http.StatusNotFound},
		{cookbook.ErrAmbiguous, http.StatusBadRequest},
	}
	for _, c := range cases {
		status, retry, ok := Status(c.err)
		if !ok || status != c.want || retry != "" {
			t.Errorf("Status(%v) = %d, %q, %v; want %d, \"\", true", c.err, status, retry, ok, c.want)
		}
	}
}

func TestStatusLeavesUnknownErrorsToTheCaller(t *testing.T) {
	if _, _, ok := Status(errors.New("boom")); ok {
		t.Fatal("Status claimed an error it does not map")
	}
}
