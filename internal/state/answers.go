package state

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ajchili/breview/internal/forge"
)

// Answer is a question put to the coding agent about a change and its
// reply, shown inline in the review.
type Answer struct {
	ID string `json:"id"`
	// Parent is the ID of the first answer in the conversation this one
	// follows up on; empty for a conversation's first question.
	Parent string `json:"parent,omitempty"`
	// Position anchors the answer to the line or selection it was asked
	// about; nil for questions about the whole change.
	Position *forge.Position `json:"position,omitempty"`
	// Focus is the human-readable form of Position given to the agent.
	Focus    string `json:"focus,omitempty"`
	Question string `json:"question"`
	Agent    string `json:"agent"`
	// Text is the reply; empty while Pending.
	Text    string `json:"text,omitempty"`
	Pending bool   `json:"pending,omitempty"`
	Error   string `json:"error,omitempty"`
	// HeadSHA is the commit the agent looked at.
	HeadSHA    string    `json:"head_sha,omitempty"`
	AskedAt    time.Time `json:"asked_at"`
	AnsweredAt time.Time `json:"answered_at,omitempty"`
}

// Thread is a conversation: the first answer and its follow-ups, oldest
// first, as indexes into the answers they were grouped from.
type Thread []int

// Threads groups answers into conversations, in the order each started.
// A follow-up whose first answer is gone starts its own.
func Threads(as []Answer) []Thread {
	root := map[string]int{} // answer ID → thread index
	var out []Thread
	for i, a := range as {
		if t, ok := root[a.Parent]; ok && a.Parent != "" {
			out[t] = append(out[t], i)
			continue
		}
		root[a.ID] = len(out)
		if a.Parent != "" {
			root[a.Parent] = len(out)
		}
		out = append(out, Thread{i})
	}
	return out
}

// ThreadID is the ID follow-ups to a use as their Parent.
func ThreadID(a Answer) string {
	if a.Parent != "" {
		return a.Parent
	}
	return a.ID
}

// Answers stores agent answers, one file per change.
type Answers struct {
	Dir string
	mu  sync.Mutex
}

// NewAnswers returns a store rooted at <data dir>/answers.
func NewAnswers() (*Answers, error) {
	d, err := DataDir()
	if err != nil {
		return nil, err
	}
	return &Answers{Dir: filepath.Join(d, "answers")}, nil
}

// Load returns the change's answers, oldest first; missing or unreadable
// means none.
func (a *Answers) Load(ref forge.ChangeRef) []Answer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.load(ref)
}

func (a *Answers) load(ref forge.ChangeRef) []Answer {
	var out []Answer
	if data, err := os.ReadFile(refPath(a.Dir, ref)); err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return out
}

// Update applies fn to the change's answers and saves the result.
func (a *Answers) Update(ref forge.ChangeRef, fn func([]Answer) []Answer) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := fn(a.load(ref))
	return writeJSON(refPath(a.Dir, ref), next, len(next) == 0)
}

// RecoverAll marks answers still pending in every change (left by a
// breview that exited before the agent replied) as failed. Call it once
// at startup, before any question is asked.
func (a *Answers) RecoverAll() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return filepath.WalkDir(a.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".json" {
			return nil //nolint:nilerr // a missing or unreadable dir has nothing to recover
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil //nolint:nilerr // skip unreadable files
		}
		var as []Answer
		if json.Unmarshal(data, &as) != nil {
			return nil
		}
		changed := false
		for i := range as {
			if as[i].Pending {
				as[i].Pending, as[i].Error = false, "breview was closed before the agent answered"
				changed = true
			}
		}
		if !changed {
			return nil
		}
		return writeJSON(p, as, false)
	})
}
