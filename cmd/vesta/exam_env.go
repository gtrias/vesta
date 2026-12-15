package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/fleet"
)

// examEnv is the Env the daemon runs Exams in: the Harness is omp headless, pointed at this Host's own endpoint as the
// Exam Client, like `vesta exam probe` and `vesta exam attempt` with their defaults.
type examEnv struct {
	listen  []string
	catalog func() *cookbook.Catalog
	omp     string
	client  string
	store   func() *audition.Store
}

func newExamEnv(h config.Host, live *cookbook.Live) examEnv {
	return examEnv{listen: h.Listen, catalog: live.Current, omp: ompBinary, client: "exam", store: auditionStore}
}

func (e examEnv) keyPath() (string, error) {
	p := clients.KeyPath(config.ConfigDir(), e.client)
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("no key for Client %s\nnext: vesta clients add %s --harness other", e.client, e.client)
	}
	return p, nil
}

func (e examEnv) Probe(ctx context.Context, candidate string, progress func(exam.ProbeResult)) (exam.ProbeReport, error) {
	path, err := e.keyPath()
	if err != nil {
		return exam.ProbeReport{}, err
	}
	key, err := fleet.ReadKey(path)
	if err != nil {
		return exam.ProbeReport{}, err
	}
	p := exam.Prober{BaseURL: clients.EndpointBase(e.listen), Key: key, Model: candidate, Timeout: 120 * time.Second, Progress: progress}
	return p.Run(ctx, exam.ProbeCases())
}

func (e examEnv) Attempt(ctx context.Context, x exam.Exercise, number int, candidate, mode string) (exam.Attempt, error) {
	path, err := e.keyPath()
	if err != nil {
		return exam.Attempt{}, err
	}
	h := exam.Harness{Omp: e.omp, BaseURL: clients.EndpointBase(e.listen), KeyFile: path, Model: candidate, Mode: mode,
		Wall: exam.DefaultWall, Turns: exam.DefaultTurns}
	return exam.RunAttempt(ctx, x, number, h)
}

func (e examEnv) Judge(model, candidate string, confirmQuota bool) (exam.Judge, error) {
	cat := e.catalog()
	if cat == nil {
		return nil, errors.New("the catalog is not loaded")
	}
	if err := checkJudgeModel(cat, model, []string{candidate}, confirmQuota, false); err != nil {
		return nil, err
	}
	return examJudge(model, 10*time.Minute), nil
}

func (e examEnv) Launch(candidate string) (string, bool, error) {
	cat := e.catalog()
	if cat == nil {
		return "", false, errors.New("the catalog is not loaded")
	}
	return exam.LaunchDigest(cat, candidate)
}

func (e examEnv) OutputPrice(model string) *float64 {
	prices, err := e.store().Prices()
	if err != nil {
		return nil
	}
	if p, ok := prices.Price(model, audition.CatOutput); ok {
		return &p
	}
	return nil
}

func (e examEnv) Plan(model string) string {
	cat := e.catalog()
	if cat == nil {
		return ""
	}
	plan, paid := audition.PlanOf(cat.Plans, model)
	if !paid {
		return ""
	}
	return plan
}
