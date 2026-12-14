package ui

import (
	"net/http"

	"github.com/vestahq/vesta/internal/clients"
)

// cookieName is the browser cookie that holds a web client's token.
const cookieName = "vesta_ui"

// session returns the web client the request's cookie names. It is looked up on every call, so a removed
// client stops working at its next check. A token of any other harness is refused.
func (h *handler) session(r *http.Request) (clients.Client, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return clients.Client{}, false
	}
	cl, ok := h.d.Keys.Lookup(c.Value)
	if !ok || cl.Harness != "web" {
		return clients.Client{}, false
	}
	return cl, true
}
