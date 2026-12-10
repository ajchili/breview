package state

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ajchili/breview/internal/forge"
)

// Pending is the local, not-yet-submitted review for a change.
type Pending struct {
	// HeadSHA is the commit the drafts were written against, to warn when
	// the change moves before submitting.
	HeadSHA string        `json:"head_sha,omitempty"`
	Body    string        `json:"body,omitempty"` // review summary
	Drafts  []forge.Draft `json:"drafts,omitempty"`
}

// Empty reports whether there is nothing to submit or keep.
func (p Pending) Empty() bool { return strings.TrimSpace(p.Body) == "" && len(p.Drafts) == 0 }

// Drafts stores pending reviews, one file per change.
type Drafts struct {
	Dir string
}

// NewDrafts returns a store rooted at <data dir>/drafts.
func NewDrafts() (*Drafts, error) {
	d, err := DataDir()
	if err != nil {
		return nil, err
	}
	return &Drafts{Dir: filepath.Join(d, "drafts")}, nil
}

// Load returns the pending review for a change; missing means empty.
// A corrupt file is an error, so drafts are never silently overwritten.
func (d *Drafts) Load(ref forge.ChangeRef) (Pending, error) {
	var p Pending
	data, err := os.ReadFile(refPath(d.Dir, ref))
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal(data, &p)
}

// Save writes the pending review, removing the file once it's empty.
func (d *Drafts) Save(ref forge.ChangeRef, p Pending) error {
	return writeJSON(refPath(d.Dir, ref), p, p.Empty())
}

// NewID returns a random draft ID.
func NewID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
