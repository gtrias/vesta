// Package httpjson writes the JSON replies the endpoint, the control socket and the web UI share.
package httpjson

import (
	"encoding/json"
	"net/http"
)

// Write sends v as a JSON reply with the given status.
func Write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// A failed write means the client has gone; there is nothing left to report to.
	_ = json.NewEncoder(w).Encode(v)
}

// Error sends msg as {"error": msg} with the given status.
func Error(w http.ResponseWriter, status int, msg string) {
	Write(w, status, map[string]string{"error": msg})
}
