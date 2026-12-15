package endpoint

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
)

// parseMultipart reads raw as the multipart/form-data body a transcription request is: the model is its "model" form
// field. The body is not decoded further, so the audio is never copied beyond the one read. The error says what is
// wrong with it.
func parseMultipart(raw []byte, contentType string) (*reqBody, error) {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		return nil, errors.New("Content-Type is not multipart/form-data with a boundary")
	}
	b := &reqBody{raw: raw, obj: map[string]any{}, boundary: params["boundary"]}
	mr := multipart.NewReader(bytes.NewReader(raw), b.boundary)
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			return b, nil
		}
		if err != nil {
			return nil, err
		}
		if p.FormName() != "model" || p.FileName() != "" {
			continue
		}
		v, err := io.ReadAll(io.LimitReader(p, 1<<10))
		if err != nil {
			return nil, err
		}
		b.model = strings.TrimSpace(string(v))
	}
}

// rewriteMultipart returns the body with its "model" field set to name and every other part as it was, in order.
func (b *reqBody) rewriteMultipart(name string) ([]byte, error) {
	if name == b.model {
		return b.raw, nil
	}
	var out bytes.Buffer
	w := multipart.NewWriter(&out)
	if err := w.SetBoundary(b.boundary); err != nil {
		return nil, fmt.Errorf("boundary: %w", err)
	}
	mr := multipart.NewReader(bytes.NewReader(b.raw), b.boundary)
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		dst, err := w.CreatePart(p.Header)
		if err != nil {
			return nil, err
		}
		if p.FormName() == "model" && p.FileName() == "" {
			_, err = io.WriteString(dst, name)
		} else {
			_, err = io.Copy(dst, p)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// setBodyType sets the Content-Type of a forwarded body: JSON, except for a transcription, whose multipart type the
// caller sent and whose boundary the forwarded body keeps.
func setBodyType(h http.Header, path string) {
	if path != transcriptionsPath {
		h.Set("Content-Type", "application/json")
	}
}

// transcriptionsPath is the route of transcription requests; apiTranscriptions labels their telemetry requests.
const (
	transcriptionsPath = "/v1/audio/transcriptions"
	apiTranscriptions  = "transcriptions"
)
