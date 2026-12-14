// Package prove runs the Registry lab's gates against a recipe's Deployment on this Host (ADR 0005) and records what
// the lab cannot see: the peak card memory the run reached past load, as a measured event Fit reads. A passing proof
// goes into the Cookbook recipe's proof list.
package prove

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/telemetry"
)

// Manager is what prove needs of deploy.Manager: start a model and stop it again.
type Manager interface {
	Ensure(ctx context.Context, name string, cause deploy.Cause) (deploy.Status, error)
	Down(ctx context.Context, name string) ([]deploy.Halted, error)
}

// Cookbook writes one file of the Cookbook, commits and pushes it (draft.Store.Commit).
type Cookbook interface {
	Commit(ctx context.Context, rel string, data []byte, msg string) (commit string, pushErr, err error)
}

// Store is what prove needs of the telemetry store: the Deployment's samples, and the measured event.
type Store interface {
	DeploymentPeakVRAM(host, deployment string, from, to time.Time) (uint64, error)
	AddEvent(e telemetry.Event) error
}

// Request names the model to prove. KeepRunning leaves its Deployment up afterwards.
type Request struct {
	Model       string `json:"model"`
	KeepRunning bool   `json:"keep_running"`
}

// Result is what one prove run found. The JSON names are part of the control API.
type Result struct {
	Recipe     string  `json:"recipe"`
	Deployment string  `json:"deployment"`
	Passed     bool    `json:"passed"`
	Gates      string  `json:"gates"`   // the gates that passed, space-separated
	Failed     string  `json:"failed"`  // the gates that did not, space-separated
	TPS        float64 `json:"tps"`     // decode tokens/s
	Prefill    float64 `json:"prefill"` // prefill tokens/s at 16k, 0 when the lab measured none
	Served     string  `json:"served"`
	PeakVRAM   uint64  `json:"peak_vram"` // the most card memory the Deployment held during the run; 0 when no sample
	Evidence   string  `json:"evidence"`  // the lab's run record, kept under the data directory
	Path       string  `json:"path"`      // the Cookbook file the proof went into; "" when none was written
	Commit     string  `json:"commit"`
	PushError  string  `json:"push_error"`
	Note       string  `json:"note"` // why a passing proof was not written, "" otherwise
	Running    bool    `json:"running"`
}

// Prover proves models on this Host. Every field is required.
type Prover struct {
	Host     config.Host
	Catalog  func() *cookbook.Catalog
	Manager  Manager
	Store    Store
	Lab      Lab
	Cookbook Cookbook
	Evidence string // the directory the lab's run records are kept in
	Now      func() time.Time
}

// Run proves one model. The lab checks the recipe before its Deployment starts (a recipe the lab refuses loads
// nothing); then the Deployment starts as vesta up starts it, the gates run against it, the peak it reached is recorded
// as a measured event whether the gates pass or not, and a passing proof is added to the recipe's file when the recipe
// is the Cookbook's. The Deployment stops at the end unless KeepRunning, also when a step fails.
func (p *Prover) Run(ctx context.Context, req Request) (res Result, err error) {
	cat := p.Catalog()
	r, err := cat.Resolve(req.Model, p.Host.Cards)
	if err != nil {
		return Result{}, err
	}
	l, err := cat.Launch(r)
	if err != nil {
		return Result{}, fmt.Errorf("%s: %w", r.ID, err)
	}
	sess, err := p.Lab.Open(ctx, r, l)
	if err != nil {
		return Result{}, fmt.Errorf("prove %s: %w", r.ID, err)
	}
	defer func() {
		if cerr := sess.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("prove %s: %w", r.ID, cerr)
		}
	}()

	start := p.Now()
	st, err := p.Manager.Ensure(ctx, req.Model, deploy.CauseCLI)
	if err != nil {
		return Result{}, err
	}
	res = Result{Recipe: r.ID, Deployment: st.Name, Running: req.KeepRunning}
	if !req.KeepRunning {
		defer func() {
			if _, derr := p.Manager.Down(context.WithoutCancel(ctx), st.Name); derr != nil {
				err = errors.Join(err, fmt.Errorf("stop %s: %w", st.Name, derr))
			}
		}()
	}

	out, runErr := sess.Run(ctx, st.URL, st.Key)
	end := p.Now()
	if perr := p.recordPeak(&res, r, st.Name, start, end); perr != nil {
		return res, errors.Join(runErr, perr)
	}
	if runErr != nil {
		return res, fmt.Errorf("prove %s: %w", r.ID, runErr)
	}
	res.Passed, res.Gates, res.Failed = out.Passed, out.Gates, out.Failed
	res.TPS, res.Prefill, res.Served = out.TPS, out.Prefill, out.Served
	if res.Evidence, err = p.keep(out); err != nil {
		return res, err
	}
	if out.Passed {
		if err := p.write(ctx, &res, r, out); err != nil {
			return res, err
		}
	}
	return res, nil
}

// recordPeak reads the most card memory the Deployment held during the run and records it as a measured event. No
// sample in the window (the sampler did not run) records nothing.
func (p *Prover) recordPeak(res *Result, r cookbook.Recipe, deployment string, from, to time.Time) error {
	peak, err := p.Store.DeploymentPeakVRAM(p.Host.Name, deployment, from, to)
	if err != nil || peak == 0 {
		return err
	}
	res.PeakVRAM = peak
	return p.Store.AddEvent(telemetry.Event{At: to, Host: p.Host.Name, Deployment: deployment, Recipe: r.ID,
		Kind: telemetry.KindMeasured, Cause: telemetry.CauseProve, VRAM: peak})
}

// keep writes the lab's run record to the evidence directory under the name the lab gave it, and returns its path.
func (p *Prover) keep(out Outcome) (string, error) {
	if err := os.MkdirAll(p.Evidence, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(p.Evidence, out.RecordName)
	return path, os.WriteFile(path, out.Record, 0o644)
}

// write adds the passing proof to the recipe's Cookbook file. A Registry recipe has no file of ours: the proof is
// reported, not written.
func (p *Prover) write(ctx context.Context, res *Result, r cookbook.Recipe, out Outcome) error {
	if r.Source != "cookbook" {
		res.Note = fmt.Sprintf("%s is a Registry recipe: the proof is in %s, not written to the Cookbook", r.ID, res.Evidence)
		return nil
	}
	rel := filepath.ToSlash(r.Path)
	file, err := os.ReadFile(filepath.Join(p.Host.Cookbook, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	data, err := withProof(file, out.Proof)
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	msg := fmt.Sprintf("Prove %s: gates %s, %.0f t/s", r.ID, out.Gates, out.TPS)
	commit, pushErr, err := p.Cookbook.Commit(ctx, rel, data, msg)
	if err != nil {
		return err
	}
	res.Path, res.Commit = rel, commit
	if pushErr != nil {
		res.PushError = pushErr.Error()
	}
	return nil
}
