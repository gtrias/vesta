package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
)

// Stream timings. Tests shorten them before they start a server.
var (
	streamTick   = time.Second
	streamSample = 2 * time.Second
	streamPing   = 15 * time.Second
)

type authorizerKey struct{}

// WithAuthorizer returns ctx carrying ok. A stream calls ok on every tick and ends once it returns false.
func WithAuthorizer(ctx context.Context, ok func() bool) context.Context {
	return context.WithValue(ctx, authorizerKey{}, ok)
}

// Authorized reports whether r may keep its stream open. It is true when no authorizer is set, as on the
// owner-only socket.
func Authorized(r *http.Request) bool {
	ok, set := r.Context().Value(authorizerKey{}).(func() bool)
	return !set || ok()
}

// streamState is the state message: the models, the active claims, whether free holds the cards, the units of host.json's
// yield with their Keeps, the cards that fell off the bus, and the Catalog refused since the last good one.
type streamState struct {
	Models       []ModelView       `json:"models"`
	Claims       []string          `json:"claims"`
	Held         bool              `json:"held"`
	Units        []deploy.UnitView `json:"units"`
	GPULost      []string          `json:"gpu_lost"`
	GPUUnusable  string            `json:"gpu_unusable"`
	BerthDown    string            `json:"berth_down"`
	CatalogError *cookbook.Refusal `json:"catalog_error"`
	Foreign      *ForeignVRAM      `json:"foreign"`
}

// streamCursor is the pair of ids a stream has sent up to: the newest event and the newest request. Every message of
// a stream carries it as its SSE id ("EVENT.REQUEST"), so a browser's own reconnect (Last-Event-ID) or a client's
// ?after= continues where the last message left off.
type streamCursor struct{ event, request int64 }

func (c streamCursor) String() string { return fmt.Sprintf("%d.%d", c.event, c.request) }

func parseStreamCursor(s string) (streamCursor, error) {
	e, r, ok := strings.Cut(s, ".")
	var c streamCursor
	var err1, err2 error
	c.event, err1 = strconv.ParseInt(e, 10, 64)
	c.request, err2 = strconv.ParseInt(r, 10, 64)
	if !ok || err1 != nil || err2 != nil || c.event < 0 || c.request < 0 {
		return streamCursor{}, fmt.Errorf("stream cursor %q: want EVENT.REQUEST, two row ids", s)
	}
	return c, nil
}

// startCursor is where a new stream begins: after the ids the client names (the Last-Event-ID header, which a
// browser sends when it reconnects, wins over ?after=, which the page put in the URL when it opened the stream) or
// at the newest ids when it names none. A named id above the newest (the database was replaced) counts as the newest.
func startCursor(r *http.Request, newest streamCursor) (c streamCursor, resumed bool, err error) {
	named := r.Header.Get("Last-Event-ID")
	if named == "" {
		named = r.URL.Query().Get("after")
	}
	if named == "" {
		return newest, false, nil
	}
	c, err = parseStreamCursor(named)
	if err != nil {
		return streamCursor{}, false, err
	}
	return streamCursor{min(c.event, newest.event), min(c.request, newest.request)}, true, nil
}

// streamConn is one open GET /stream connection and the cursors it has sent up to.
type streamConn struct {
	d         Deps
	w         http.ResponseWriter
	fl        http.Flusher
	lastState []byte
	cursor    streamCursor
	sampleAt  time.Time // when the newest sample sent was taken
}

// streamRoute serves GET /stream: one SSE loop per connection. The first state message is sent before the
// loop, so a Status or store error there is a 500 rather than an empty stream. A new stream starts at the newest event
// and request, unless the client names a cursor (see startCursor): then the rows after it are sent at once.
func streamRoute(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		fl, ok := w.(http.Flusher)
		if !ok {
			writeError(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
			return
		}
		reply, err := Status(d)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		var newest streamCursor
		newest.event, newest.request, err = d.Store.LastIDs(d.Host.Name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		start, resumed, err := startCursor(r, newest)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)

		s := &streamConn{d: d, w: w, fl: fl, cursor: start}
		if s.sendState(reply) != nil {
			return
		}
		if resumed && s.sendRows() != nil {
			return
		}
		tick := time.NewTicker(streamTick)
		defer tick.Stop()
		sample := time.NewTicker(streamSample)
		defer sample.Stop()
		ping := time.NewTicker(streamPing)
		defer ping.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-d.Stopping:
				return
			case <-tick.C:
				if !Authorized(r) {
					return
				}
				if s.tick() != nil {
					return
				}
			case <-sample.C:
				if s.sendSample() != nil {
					return
				}
			case <-ping.C:
				if s.write("ping", []byte("{}")) != nil {
					return
				}
			}
		}
	}
}

// tick recomputes the state and sends whatever changed since the last tick.
func (s *streamConn) tick() error {
	reply, err := Status(s.d)
	if err != nil {
		return err
	}
	if err := s.sendState(reply); err != nil {
		return err
	}
	return s.sendRows()
}

// sendRows sends the events, then the requests, written since the cursor.
func (s *streamConn) sendRows() error {
	if err := s.sendEvents(); err != nil {
		return err
	}
	return s.sendRequests()
}

// sendState sends the state message when its JSON differs from the last one sent.
func (s *streamConn) sendState(reply StatusReply) error {
	payload, err := json.Marshal(streamState{Models: reply.Models, Claims: reply.Claims, Held: reply.Held, Units: reply.Units, GPULost: reply.GPULost, GPUUnusable: reply.GPUUnusable, BerthDown: reply.BerthDown, CatalogError: reply.CatalogError, Foreign: reply.Foreign})
	if err != nil {
		return err
	}
	if bytes.Equal(payload, s.lastState) {
		return nil
	}
	s.lastState = payload
	return s.write("state", payload)
}

// sendEvents sends the events with an id above the cursor, oldest first.
func (s *streamConn) sendEvents() error {
	evs, err := s.d.Store.EventsAfter(s.d.Host.Name, s.cursor.event)
	if err != nil {
		return err
	}
	for _, e := range evs {
		s.cursor.event = e.ID
		if err := s.writeValue("event", EventView{StoredEvent: e, Alias: s.d.Catalog.Current().AliasFor(e.Recipe)}); err != nil {
			return err
		}
	}
	return nil
}

// sendRequests sends the requests with an id above the cursor, oldest first.
func (s *streamConn) sendRequests() error {
	rs, err := s.d.Store.RequestsAfter(s.d.Host.Name, s.cursor.request)
	if err != nil {
		return err
	}
	for _, rq := range rs {
		s.cursor.request = rq.ID
		if err := s.writeValue("request", rq); err != nil {
			return err
		}
	}
	return nil
}

// sendSample sends the newest sample when it is newer than the one sent before: the sampler writes one a second, so
// a tick that finds the same one has nothing to say.
func (s *streamConn) sendSample() error {
	x, ok, err := s.d.Store.NewestSample(s.d.Host.Name)
	if err != nil {
		return err
	}
	if !ok || !x.At.After(s.sampleAt) {
		return nil
	}
	s.sampleAt = x.At
	return s.writeValue("sample", x)
}

// writeValue marshals v and writes it as one message named event.
func (s *streamConn) writeValue(event string, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.write(event, payload)
}

// write writes one SSE message and flushes it. Every message carries the cursor as its id, so the id a browser keeps
// is never older than the last row it was sent.
func (s *streamConn) write(event string, payload []byte) error {
	if _, err := fmt.Fprintf(s.w, "id: %s\nevent: %s\ndata: %s\n\n", s.cursor, event, payload); err != nil {
		return err
	}
	s.fl.Flush()
	return nil
}
