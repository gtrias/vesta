//go:build uidev

package main

import (
	"testing"

	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/executor/executortest"
)

// The dev server's fake stands in for Berth in the UI, so it keeps the same contract.
func TestFakeExecContract(t *testing.T) {
	executortest.Run(t, func(t *testing.T) executortest.Harness {
		return executortest.Harness{
			Exec: newFakeExec(0, 0),
			Spec: executor.Spec{Name: fakeModels[0].stem, Argv: []string{"sleep", "300"}},
		}
	})
}
