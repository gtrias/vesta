package main

import (
	"context"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/starter"
)

// startTTL is how long the Get started card's reading is reused: doctor asks Docker and the GPU, and the suggestion
// may ask the hub for a download's size, so a page that reloads does not repeat them.
const startTTL = 20 * time.Second

// startReader is control.StartFunc over this Host's files and machine: the same readings `vesta doctor`, `suggest` and
// `connect` make, in one reply for the web UI. The last reading is kept for startTTL.
type startReader struct {
	mu   sync.Mutex
	at   time.Time
	last control.StartReply
}

// Read is the control.StartFunc.
func (s *startReader) Read(context.Context) (control.StartReply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.at.IsZero() && time.Since(s.at) < startTTL {
		return fresh(s.last), nil
	}
	reply, err := readStart()
	if err != nil {
		return control.StartReply{}, err
	}
	s.last, s.at = reply, time.Now()
	return fresh(reply), nil
}

// fresh is reply with the one part that changes between readings, which Client exists, read again.
func fresh(reply control.StartReply) control.StartReply {
	reply.Tools = startTools()
	return reply
}

// readStart makes the reading: doctor over the machine, the first model suggested, the Harnesses, the alias a Harness
// asks for and a request that repeats it.
func readStart() (control.StartReply, error) {
	var reply control.StartReply
	findings := checkHost(hostCheckEnv())
	blocking, toFix, passed := doctorGroups(findings)
	reply.Doctor = control.StartDoctor{OK: len(blocking) == 0, Blocking: blocking, ToFix: toFix, Passed: len(passed)}

	h, _, cat, err := mergedCatalog()
	if err != nil {
		// No Catalog to suggest from: doctor's findings already say why.
		reply.Suggest.Why = err.Error()
	} else {
		in, err := starterInput(h, cat)
		if err != nil {
			return reply, err
		}
		res := starter.Select(in, starter.Options{N: 1})
		reply.Suggest = control.StartSuggest{Card: in.Card, Why: res.Why, Closest: res.Closest}
		if len(res.Picks) > 0 {
			reply.Suggest.Pick = &res.Picks[0]
		}
	}
	if alias, err := connectAlias(h); err == nil {
		reply.Alias = alias
		reply.Curl = connectCurl(clients.EndpointBase(h.Listen), clients.KeyPath(config.ConfigDir(), connectOther), alias)
	}
	reply.Tools = startTools()
	return reply, nil
}

// startTools lists every Harness `vesta connect` takes, and `other`, with whether its program is on PATH and whether
// a Client holds its key.
func startTools() []control.StartTool {
	have := map[string]bool{}
	if keys, err := clients.OpenKeys(config.ConfigDir()); err == nil {
		for _, c := range keys.List() {
			have[c.Harness] = true
		}
	}
	var tools []control.StartTool
	for _, ch := range connectHarnesses {
		_, err := lookPath(ch.bin)
		tools = append(tools, control.StartTool{Harness: ch.name, Found: err == nil, Connected: have[ch.name], Command: "vesta connect " + ch.name})
	}
	return append(tools, control.StartTool{Harness: connectOther, Found: true, Connected: have[connectOther], Command: "vesta connect " + connectOther})
}
