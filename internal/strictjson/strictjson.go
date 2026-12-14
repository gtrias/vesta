// Package strictjson decodes the JSON files Vesta owns (host.json, the Cookbook's) so a misspelt key is an error.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// Decode decodes b into v, refusing fields v does not have, so a misspelt key is an error rather than ignored (it
// would otherwise fall back to a default without a word), and anything after the value.
func Decode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("unexpected data after the top-level value")
	}
	return nil
}
