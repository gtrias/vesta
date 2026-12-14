package audition

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/vestahq/vesta/internal/atomicfile"
)

// Usage is omp's account of one call: its tokens by category and what each category cost in API-equivalent $. The
// JSON names are omp's, so one type reads omp's session messages, `omp -p --mode json`, the prototype's files and
// the Store's answers.
type Usage struct {
	Input      int `json:"input"`
	Output     int `json:"output"`
	CacheRead  int `json:"cacheRead"`
	CacheWrite int `json:"cacheWrite"`
	Cost       struct {
		Input      float64 `json:"input"`
		Output     float64 `json:"output"`
		CacheRead  float64 `json:"cacheRead"`
		CacheWrite float64 `json:"cacheWrite"`
		Total      float64 `json:"total"`
	} `json:"cost"`
}

// The token categories omp prices separately: the keys of a model's Prices.
const (
	CatInput      = "input"
	CatOutput     = "output"
	CatCacheRead  = "cache_read"
	CatCacheWrite = "cache_write"
)

var categories = []string{CatInput, CatOutput, CatCacheRead, CatCacheWrite}

// tokens is the number of tokens of a category.
func (u Usage) tokens(cat string) int {
	switch cat {
	case CatInput:
		return u.Input
	case CatOutput:
		return u.Output
	case CatCacheRead:
		return u.CacheRead
	}
	return u.CacheWrite
}

// cost is what omp charged for the tokens of a category.
func (u Usage) cost(cat string) float64 {
	switch cat {
	case CatInput:
		return u.Cost.Input
	case CatOutput:
		return u.Cost.Output
	case CatCacheRead:
		return u.Cost.CacheRead
	}
	return u.Cost.CacheWrite
}

// Prices are the per-token prices learned from omp's own records, in API-equivalent $ per million tokens, by
// provider/model and category. A category that is absent has no learned price (a price of 0 is a free category).
type Prices map[string]map[string]float64

// Price is model's price for a category per million tokens; ok is false when none was learned.
func (p Prices) Price(model, cat string) (float64, bool) {
	v, ok := p[model][cat]
	return v, ok
}

// priceSum is the tokens of a category and what they cost.
type priceSum struct {
	tokens int
	cost   float64
}

// Learner sums omp's recorded tokens and costs per model and category, and turns the sums into Prices.
type Learner struct {
	sums map[string]map[string]*priceSum
	seen map[string]bool // the session steps already added, by "<session path>:<entry id>"
}

// NewLearner returns a Learner that has seen nothing.
func NewLearner() *Learner {
	return &Learner{sums: map[string]map[string]*priceSum{}, seen: map[string]bool{}}
}

// AddStep counts the usage of the step entry of session once, however often it is offered: a Sample's reference is
// a step omp's sessions hold too.
func (l *Learner) AddStep(session, entry, model string, u Usage) {
	if session != "" && entry != "" {
		key := session + ":" + entry
		if l.seen[key] {
			return
		}
		l.seen[key] = true
	}
	l.Add(model, u)
}

// Add counts the usage of one call of model.
func (l *Learner) Add(model string, u Usage) {
	for _, c := range categories {
		n := u.tokens(c)
		if n <= 0 {
			continue
		}
		m := l.sums[model]
		if m == nil {
			m = map[string]*priceSum{}
			l.sums[model] = m
		}
		s := m[c]
		if s == nil {
			s = &priceSum{}
			m[c] = s
		}
		s.tokens += n
		s.cost += u.cost(c)
	}
}

// Prices are the learned prices: cost over tokens per million, for each category that has tokens. A category with
// none stays unknown.
func (l *Learner) Prices() Prices {
	out := Prices{}
	for model, cats := range l.sums {
		out[model] = map[string]float64{}
		for c, s := range cats {
			out[model][c] = round(s.cost/float64(s.tokens)*1e6, 6)
		}
	}
	return out
}

// merge overlays learned on p: a category learned again takes the new price, one not seen keeps the old.
func (p Prices) merge(learned Prices) {
	for model, cats := range learned {
		if p[model] == nil {
			p[model] = map[string]float64{}
		}
		maps.Copy(p[model], cats)
	}
}

func (s *Store) pricesPath() string { return filepath.Join(s.Dir, "prices.json") }

// Prices reads the learned prices; none when nothing was learned yet.
func (s *Store) Prices() (Prices, error) {
	b, err := os.ReadFile(s.pricesPath())
	if errors.Is(err, fs.ErrNotExist) {
		return Prices{}, nil
	}
	if err != nil {
		return nil, err
	}
	p := Prices{}
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", s.pricesPath(), err)
	}
	return p, nil
}

// learnStore adds every Answer of the Store to l: the candidates' answers and the references of the Samples.
func (s *Store) learnStore(l *Learner) error {
	idx, err := s.Index()
	if err != nil {
		return err
	}
	for _, x := range idx {
		l.AddStep(x.Session, x.Entry, x.Reference.Model, x.Reference.Usage)
	}
	answers, err := s.Answers()
	if err != nil {
		return err
	}
	for k, a := range answers {
		l.Add(k.Model, a.Usage)
	}
	return nil
}

// learn adds the usage of the assistant messages of the session to l.
func (s *session) learn(l *Learner, path string) {
	for _, e := range s.entries {
		if m := e.Message; e.Type == "message" && m != nil && m.Role == "assistant" && m.Model != "" {
			l.AddStep(path, e.ID, modelOf(m), m.Usage)
		}
	}
}

// SavePrices merges what l learned into the Store's prices.json, keeping the prices of categories l did not see.
func (s *Store) SavePrices(l *Learner) error {
	have, err := s.Prices()
	if err != nil {
		return err
	}
	have.merge(l.Prices())
	b, err := json.MarshalIndent(have, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	return atomicfile.Write(s.pricesPath(), append(b, '\n'), 0o644)
}

// LearnPrices learns from the Store's answers and saves the prices; `vesta audition sample` also learns from omp's
// sessions as it scans them.
func (s *Store) LearnPrices() error {
	l := NewLearner()
	if err := s.learnStore(l); err != nil {
		return err
	}
	return s.SavePrices(l)
}
