package handoff

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// KindDesign is one version of a design. Its body is the text as it was
	// received. ReplyTo names the version before it.
	KindDesign = "design"
	// KindApproval approves the design version in ReplyTo, and no other.
	KindApproval = "approval"
)

// designData is the data of a KindDesign record. What the text says is read
// from the body again and not repeated here.
type designData struct {
	Design      string       `json:"design,omitempty"` // empty in the first version
	Version     int          `json:"version"`
	Conditions  []string     `json:"conditions"` // the ID of each condition, in the order of the text
	LastID      int          `json:"last_id"`    // the highest number used in a condition ID so far
	Digest      string       `json:"digest"`     // of the conditions and paths that were read from the text
	Git         *GitBase     `json:"git,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Excluded    []string     `json:"excluded,omitempty"`
}

type approvalData struct {
	Told bool `json:"told_by_user,omitempty"`
}

// Condition is a done condition. Within a design an ID always means the same
// text: an unchanged condition keeps its ID in later versions, a reworded one
// gets a new ID, since what proved the old one may not prove the new one.
type Condition struct {
	ID   string `json:"id"`
	Text string `json:"text"` // white space collapsed
}

// Approval says who approved a version.
type Approval struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	By   Party     `json:"by"`
	// Told is set when a designer session approved because the user told it to.
	Told bool `json:"told_by_user,omitempty"`
}

// DesignVersion is one version of a design. It never changes, except that it
// can be approved once.
type DesignVersion struct {
	ID       string    `json:"id"`
	Design   string    `json:"design"` // the ID of the first version
	Version  int       `json:"version"`
	Previous string    `json:"previous,omitempty"`
	Time     time.Time `json:"time"`
	Author   Party     `json:"author"`

	Title      string      `json:"title,omitempty"`
	Goal       string      `json:"goal"`
	OutOfScope string      `json:"out_of_scope"`
	Paths      []string    `json:"paths"` // for OutsidePaths
	Conditions []Condition `json:"conditions"`
	Commands   string      `json:"commands"` // shown, never run

	Git         *GitBase     `json:"git,omitempty"` // nil outside git
	Attachments []Attachment `json:"attachments,omitempty"`
	Excluded    []string     `json:"excluded,omitempty"` // secret files that were not attached
	Approval    *Approval    `json:"approval,omitempty"`
	Body        string       `json:"body"` // the exact text

	lastID int
	seq    uint64
}

// UnusableVersion is a version whose record is there but cannot be used: its
// text does not say what it said when it was saved, or its data is not valid.
// It keeps its number, and nothing can follow it.
type UnusableVersion struct {
	ID      string `json:"id"`
	Version int    `json:"version,omitempty"` // 0 if it is not known

	seq uint64
}

// Design is a design with its readable versions, oldest first.
type Design struct {
	ID       string          `json:"id"`
	Versions []DesignVersion `json:"versions"` // empty if none can be used

	Unusable []UnusableVersion `json:"unusable,omitempty"`
}

// Newest returns the last version that can be used, or an empty one.
func (d Design) Newest() DesignVersion {
	if len(d.Versions) == 0 {
		return DesignVersion{}
	}
	return d.Versions[len(d.Versions)-1]
}

// unusableAfter returns the last unusable version, if it is newer than Newest.
func (d Design) unusableAfter() (UnusableVersion, bool) {
	if n := len(d.Unusable); n > 0 && d.Unusable[n-1].seq > d.Newest().seq {
		return d.Unusable[n-1], true
	}
	return UnusableVersion{}, false
}

// mayDesign reports whether p may write and approve designs: a designer session,
// or the user outside tmux.
func mayDesign(p Party) bool {
	return p.Role == RoleDesigner && p.ID != "" || p.Role == RoleUser && p.ID == ""
}

func readDesignRecord(r Record) (DesignVersion, bool) {
	var data designData
	if r.Kind != KindDesign || !mayDesign(r.From) || json.Unmarshal(r.Data, &data) != nil {
		return DesignVersion{}, false
	}
	text, _ := parseDesign(r.Body)
	// A program that reads the text in another way must not change what was
	// approved.
	if len(text.conditions) != len(data.Conditions) || text.digest() != data.Digest {
		return DesignVersion{}, false
	}
	v := DesignVersion{
		ID: r.ID, Design: data.Design, Version: data.Version, Previous: r.ReplyTo, Time: r.Time, Author: r.From,
		Title: text.title, Goal: text.goal, OutOfScope: text.outOfScope, Paths: text.paths, Commands: text.commands,
		Git: data.Git, Attachments: data.Attachments, Excluded: data.Excluded, Body: r.Body,
		lastID: data.LastID, seq: r.Seq,
	}
	if v.Design == "" {
		v.Design = r.ID
	}
	for i, id := range data.Conditions {
		v.Conditions = append(v.Conditions, Condition{id, text.conditions[i]})
	}
	return v, true
}

// Designs returns all designs, oldest first. Records that are damaged as a whole
// are only in State.Damaged.
func (s *State) Designs() []Design {
	var out []Design
	design := map[string]int{}     // by design ID
	belongs := map[string]int{}    // by version ID, unusable ones too
	version := map[string][2]int{} // by version ID
	for _, r := range s.Records {
		switch r.Kind {
		case KindDesign:
			if !mayDesign(r.From) {
				continue // SaveDesign never writes this
			}
			v, usable := readDesignRecord(r)
			if !usable {
				v = DesignVersion{ID: r.ID, Design: r.ID}
				var data designData
				if json.Unmarshal(r.Data, &data) == nil {
					v.Version, v.Design = data.Version, cmp.Or(data.Design, r.ID)
				}
				if i, ok := belongs[r.ReplyTo]; ok {
					v.Design = out[i].ID
				}
			}
			i, ok := design[v.Design]
			if !ok {
				i = len(out)
				design[v.Design] = i
				out = append(out, Design{ID: v.Design})
			}
			belongs[v.ID] = i
			if !usable {
				out[i].Unusable = append(out[i].Unusable, UnusableVersion{v.ID, v.Version, r.Seq})
				continue
			}
			version[v.ID] = [2]int{i, len(out[i].Versions)}
			out[i].Versions = append(out[i].Versions, v)
		case KindApproval:
			at, ok := version[r.ReplyTo]
			var data approvalData
			if !ok || !mayDesign(r.From) || json.Unmarshal(r.Data, &data) != nil {
				continue
			}
			if v := &out[at[0]].Versions[at[1]]; v.Approval == nil {
				v.Approval = &Approval{ID: r.ID, Time: r.Time, By: r.From, Told: data.Told}
			}
		}
	}
	return out
}

// Design returns the design that id belongs to, with all its versions. id may
// name any of them.
func (s *State) Design(id string) (Design, error) {
	for _, d := range s.Designs() {
		if d.ID == id || slices.ContainsFunc(d.Versions, func(v DesignVersion) bool { return v.ID == id }) ||
			slices.ContainsFunc(d.Unusable, func(v UnusableVersion) bool { return v.ID == id }) {
			return d, nil
		}
	}
	r, err := s.lookup(id)
	if err == nil && r.Kind == KindDesign {
		err = fmt.Errorf("%w: %s", ErrDamaged, id)
	} else if err == nil {
		err = fmt.Errorf("%w: design %s", ErrNotFound, id)
	}
	return Design{}, err
}

// DesignVersion returns exactly the version with this ID. The ID of a design is
// that of its first version.
func (s *State) DesignVersion(id string) (DesignVersion, error) {
	d, err := s.Design(id)
	if err != nil {
		return DesignVersion{}, err
	}
	for _, v := range d.Versions {
		if v.ID == id {
			return v, nil
		}
	}
	return DesignVersion{}, fmt.Errorf("%w: design version %s cannot be used", ErrDamaged, id)
}

// ApprovedDesign returns the version if it may be sent: it must be approved
// itself, whatever other versions are. Use it in the check of the record that
// sends it.
func (s *State) ApprovedDesign(id string) (DesignVersion, error) {
	v, err := s.DesignVersion(id)
	if err == nil && v.Approval == nil {
		err = fmt.Errorf("%w: version %d of the design (%s) is not approved", ErrRefused, v.Version, id)
	}
	return v, err
}

// MustBeNewest refuses to build on a version that has a newer one, usable or not. Only a
// version that passes can still be approved.
func (s *State) MustBeNewest(id string) (Design, error) {
	d, err := s.Design(id)
	if err != nil {
		return d, err
	}
	if bad, ok := d.unusableAfter(); ok {
		return d, fmt.Errorf("%w: the newest version of the design, %s, cannot be used; save the text as a new design", ErrDamaged, bad.ID)
	}
	if n := d.Newest(); n.ID != id {
		return d, fmt.Errorf("%w: %s is not the newest version of the design, %s is", ErrConflict, id, n.ID)
	}
	return d, nil
}

// mayFollow refuses a new version after id when the numbers it would get may
// have been given already: id is not the newest version, or a damaged record
// behind it could be a newer one. The name of a damaged record tells only that
// it has neither link nor task, like every design record, so it counts for each
// design it could belong to. So does a renamed record, which still starts with
// its sequence; any other file is no record. A damaged record before id does no harm, since the
// newest version carries the numbers on.
func (s *State) mayFollow(id string) (Design, error) {
	d, err := s.MustBeNewest(id)
	if err != nil {
		return d, err
	}
	for _, bad := range s.Damaged {
		if bad.Link == "" && bad.Task == "" && leadingSeq(bad.File) > d.Newest().seq {
			return d, fmt.Errorf("%w: %s may be a newer version of this design; save the text as a new design", ErrDamaged, cmp.Or(bad.ID, bad.File))
		}
	}
	return d, nil
}

// leadingSeq returns the sequence that a file name in the log starts with, or 0.
func leadingSeq(file string) uint64 {
	digits, _, ok := strings.Cut(file, "-")
	if !ok || len(digits) != 12 {
		return 0
	}
	seq, _ := strconv.ParseUint(digits, 10, 64) // 0 for anything but digits
	return seq
}

// conditionIDs gives each condition the ID its text has in an earlier version,
// or the next free one. It also returns the highest number used so far, which
// the versions carry on: one of them may have become unreadable.
func conditionIDs(earlier []DesignVersion, texts []string) (ids []string, last int) {
	known := map[string]string{}
	for _, v := range earlier {
		for _, c := range v.Conditions {
			known[c.Text] = c.ID
		}
		last = max(last, v.lastID)
	}
	ids = make([]string, len(texts))
	for i, text := range texts {
		if ids[i] = known[text]; ids[i] == "" {
			last++
			ids[i] = "c" + strconv.Itoa(last)
		}
	}
	return ids, last
}

// digest identifies the conditions and paths of a design.
func (d designText) digest() string {
	data, _ := json.Marshal([][]string{d.conditions, d.paths}) // cannot fail
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// DesignInput is a design to save.
type DesignInput struct {
	Key      string // request key, "" for none
	Previous string // the newest version, which this one replaces; "" for a new design
	From     Party  // a designer session, or the user
	Dir      string // a directory in the checkout the design is for
	Body     string
	Attach   []string // files, relative to the top of the checkout
}

// SaveDesign stores a new version of a design, not approved. Everything that is
// wrong with it is reported at once in a *DesignError. If Previous is not the
// newest version any more, that is ErrConflict and nothing is stored. After a
// damaged record that may be a newer version it is ErrDamaged.
//
// Repeating a request with the same key returns the first version, also when
// commits were made since: it keeps the Git base it was written on.
func (s *Store) SaveDesign(in DesignInput) (DesignVersion, error) {
	if err := s.designAccess(in.From); err != nil {
		return DesignVersion{}, err
	}
	if err := checkDesignBody(in.Body); err != nil {
		return DesignVersion{}, err
	}
	top, inGit, err := s.checkout(in.Dir)
	if err != nil {
		return DesignVersion{}, err
	}
	text, problems := parseDesign(in.Body)
	data := designData{Digest: text.digest()}
	problems = append(problems, text.checkPaths(top)...)
	var wrong []Problem
	data.Attachments, data.Excluded, wrong = attach(top, in.Attach)
	if problems = append(problems, wrong...); len(problems) > 0 {
		return DesignVersion{}, &DesignError{Problems: problems}
	}

	st, err := s.State()
	if err != nil {
		return DesignVersion{}, err
	}
	first := slices.IndexFunc(st.Records, func(r Record) bool { return in.Key != "" && r.Key == in.Key && r.Kind == KindDesign })
	if first >= 0 {
		// Append compares the rest of the request.
		var old designData
		if err := json.Unmarshal(st.Records[first].Data, &old); err != nil {
			return DesignVersion{}, fmt.Errorf("%w: %s", ErrDamaged, st.Records[first].ID)
		}
		data.Design, data.Version, data.Git = old.Design, old.Version, old.Git
		data.Conditions, data.LastID = old.Conditions, old.LastID
	} else {
		var d Design
		if in.Previous != "" {
			if d, err = st.mayFollow(in.Previous); err != nil {
				return DesignVersion{}, err
			}
			data.Design, data.Version = d.ID, d.Newest().Version
		}
		data.Version++
		data.Conditions, data.LastID = conditionIDs(d.Versions, text.conditions)
		if inGit {
			if data.Git, err = readGitBase(top); err != nil {
				return DesignVersion{}, err
			}
		}
	}
	raw, err := encode(data)
	if err != nil {
		return DesignVersion{}, err
	}
	r, err := s.Append(Draft{Key: in.Key, Kind: KindDesign, From: in.From, ReplyTo: in.Previous, Body: in.Body, Data: raw}, func(st *State) error {
		if in.Previous == "" {
			return nil
		}
		// With no newer version, the number and the condition IDs are still right.
		_, err := st.mayFollow(in.Previous)
		return err
	})
	if err != nil {
		return DesignVersion{}, err
	}
	if st, err = s.State(); err != nil {
		return DesignVersion{}, err
	}
	return st.DesignVersion(r.ID)
}

// checkout returns the top of the checkout that contains dir, which must belong
// to the project of the store.
func (s *Store) checkout(dir string) (top string, inGit bool, err error) {
	if path, err := projectPath(dir); err != nil {
		return "", false, err
	} else if path != s.project {
		return "", false, fmt.Errorf("%w: the directory belongs to another project", ErrInvalid)
	}
	return checkoutTop(dir)
}

func (s *Store) designAccess(p Party) error {
	if !mayDesign(p) {
		return fmt.Errorf("%w: only a designer session or the user can write and approve designs", ErrRefused)
	}
	on, err := s.Enabled()
	if err == nil && !on {
		err = ErrNotEnabled
	}
	return err
}

// ApproveDesign approves exactly the version with this ID, which must be the
// newest one of its design. A designer session may do that only when the user
// told it to; told says so and is stored. A version that is approved already
// stays as it is, and its approval is returned.
func (s *Store) ApproveDesign(version string, by Party, told bool) (Approval, error) {
	return s.approveDesign(version, by, told, func(DesignVersion) error { return nil })
}

// ApproveShown approves for the user the version as it was shown. When anything of it is
// different in the log by now, that is a conflict, decided under the lock.
func (s *Store) ApproveShown(shown DesignVersion) (Approval, error) {
	return s.approveDesign(shown.ID, Party{Role: RoleUser}, false, func(v DesignVersion) error {
		v.Approval, shown.Approval = nil, nil
		if !reflect.DeepEqual(v, shown) {
			return fmt.Errorf("%w: design version %s is not what was shown any more: its record was changed", ErrConflict, v.ID)
		}
		return nil
	})
}

func (s *Store) approveDesign(version string, by Party, told bool, check func(DesignVersion) error) (Approval, error) {
	if err := s.designAccess(by); err != nil {
		return Approval{}, err
	}
	if by.Role == RoleUser {
		told = false // it is the user
	} else if !told {
		return Approval{}, fmt.Errorf("%w: a designer approves only when the user told it to", ErrRefused)
	}
	st, err := s.State()
	if err != nil {
		return Approval{}, err
	}
	v, err := st.DesignVersion(version)
	if err != nil {
		return Approval{}, err
	}
	if v.Approval != nil {
		return *v.Approval, check(v)
	}
	raw, err := encode(approvalData{told})
	if err != nil {
		return Approval{}, err
	}
	if _, err := s.Append(Draft{Kind: KindApproval, From: by, ReplyTo: version, Data: raw}, func(st *State) error {
		if _, err := st.MustBeNewest(version); err != nil {
			return err
		}
		v, err := st.DesignVersion(version)
		if err != nil {
			return err
		}
		return check(v)
	}); err != nil {
		return Approval{}, err
	}
	// Another process may have been first.
	if st, err = s.State(); err != nil {
		return Approval{}, err
	}
	if v, err = st.ApprovedDesign(version); err != nil {
		return Approval{}, err
	}
	return *v.Approval, nil
}

// DesignPreview is what the user sees before a design is sent.
type DesignPreview struct {
	To      Party         `json:"to"`
	Version DesignVersion `json:"version"` // with the body and the approval, if any
	Newest  string        `json:"newest"`  // another ID than the version's when there is a newer one, usable or not
}

// PreviewDesign shows what sending a version to an implementer would deliver. It
// stores nothing. The version need not be approved yet.
func (s *State) PreviewDesign(version string, to Party) (DesignPreview, error) {
	if to.Role != RoleImplementer || to.ID == "" {
		return DesignPreview{}, fmt.Errorf("%w: a design goes to an implementer session", ErrInvalid)
	}
	v, err := s.DesignVersion(version)
	if err != nil {
		return DesignPreview{}, err
	}
	d, err := s.Design(version)
	if err != nil {
		return DesignPreview{}, err
	}
	newest := d.Newest().ID
	if bad, ok := d.unusableAfter(); ok {
		newest = bad.ID
	}
	return DesignPreview{To: to, Version: v, Newest: newest}, nil
}
