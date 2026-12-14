package exam

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Session is what an Exercise takes from an omp session: where and when it ran, and the task it was given.
type Session struct {
	ID    string
	Path  string
	Cwd   string // the directory omp ran in
	Start time.Time
	End   time.Time // the last entry's time
	Task  string    // the first user message
}

// FindSession returns the session file of ref: a path to one, or the id (or any unique part of it) of a session
// under dir, omp's sessions directory.
func FindSession(dir, ref string) (string, error) {
	if fi, err := os.Stat(ref); err == nil && !fi.IsDir() {
		return ref, nil
	}
	if ref == "" || strings.ContainsAny(ref, `/\*?[`) {
		return "", fmt.Errorf("no omp session %q", ref)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*", "*"+ref+"*.jsonl"))
	if err != nil {
		return "", err
	}
	switch len(paths) {
	case 0:
		return "", fmt.Errorf("no omp session %q under %s", ref, dir)
	case 1:
		return paths[0], nil
	}
	return "", fmt.Errorf("%q names %d omp sessions; give more of its id", ref, len(paths))
}

// ReadSession reads an omp session file's id, directory, times and first task. Lines that are not JSON are skipped, as
// omp does.
func ReadSession(path string) (Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return Session{}, err
	}
	defer f.Close()
	s := Session{Path: path}
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var e struct {
				Type      string    `json:"type"`
				ID        string    `json:"id"`
				Cwd       string    `json:"cwd"`
				Timestamp time.Time `json:"timestamp"`
				Message   *struct {
					Role    string          `json:"role"`
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &e) == nil {
				switch {
				case e.Type == "session":
					s.ID, s.Cwd, s.Start = e.ID, e.Cwd, e.Timestamp
				case e.Type == "message" && e.Message != nil && e.Message.Role == "user" && s.Task == "":
					s.Task = strings.TrimSpace(contentText(e.Message.Content))
				}
				if !e.Timestamp.IsZero() && e.Timestamp.After(s.End) {
					s.End = e.Timestamp
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return Session{}, err
		}
	}
	if s.ID == "" || s.Start.IsZero() {
		return Session{}, fmt.Errorf("%s is not an omp session file", path)
	}
	return s, nil
}

// contentText is the text of a message's content: a string, or the text blocks of a list.
func contentText(raw json.RawMessage) string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
