package handoff

import (
	"bytes"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Version is the record and project file format written by this program.
const Version = 1

const (
	// MaxBody is the largest body, in bytes.
	MaxBody = 256 * 1024
	// MaxData is the largest data value, in bytes.
	MaxData = 256 * 1024
	// maxKey is the longest request key, in bytes.
	maxKey = 200
	// maxSeq is the highest sequence that fits in a file name.
	maxSeq = 999_999_999_999
	// maxName is the longest session name, in bytes.
	maxName = 1024
)

// maxFile bounds every file, for reading and for writing. JSON can write one
// body byte as six ("\u0001"), so the largest legal record is well above
// MaxBody. It is lowered in tests.
var maxFile = 6*(MaxBody+MaxData) + 64*1024

var (
	ErrInvalid     = errors.New("invalid input")
	ErrTooLarge    = fmt.Errorf("%w: too large", ErrInvalid)
	ErrNotEnabled  = errors.New("handoff is not enabled for this project")
	ErrRefused     = errors.New("refused")
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("conflict")
	ErrDamaged     = errors.New("damaged record")
	ErrUnsafePath  = errors.New("not a regular file or directory")
	ErrUnsupported = errors.New("not supported by this version of claude-dashboard")
	ErrBusy        = errors.New("the mailbox is locked by another process")
)

// Role says what a party does in the exchange.
type Role string

const (
	RoleDesigner    Role = "designer"
	RoleImplementer Role = "implementer"
	RoleUser        Role = "user"
)

// Party is one end of a message. ID is the session instance ID; it is empty
// for a user who acts from outside a session.
type Party struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	Role Role   `json:"role,omitempty"`
}

// Kinds with a meaning in storage. Other kinds are free names.
const (
	// KindMessage is a plain message. Prune removes old ones once they are read.
	KindMessage = "message"
	// KindRead marks the record in ReplyTo as read. Store.Ack writes it.
	KindRead = "read"
	// KindAssign puts the party in To in the place of the task's designer or
	// implementer, by its role, and moves the task to Link. Only the user does
	// that: see Task.admit.
	KindAssign = "assign"

	// readKey starts the request key of a read mark; no other kind may use it.
	readKey = "read:"
)

// Self as the Link or Task of a draft starts a new one: the record's own ID
// becomes the link or task ID.
const Self = "self"

// Draft is what a caller supplies for a new record.
type Draft struct {
	Key     string          `json:"key,omitempty"` // request key, "" for none
	Kind    string          `json:"kind"`
	Link    string          `json:"link,omitempty"`
	Task    string          `json:"task,omitempty"`
	State   TaskState       `json:"state,omitempty"` // state the task enters
	From    Party           `json:"from"`
	To      Party           `json:"to"`
	ReplyTo string          `json:"reply_to,omitempty"`
	Body    string          `json:"body,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"` // fields of the kind
}

// Record is one entry of the log. It is never changed after it is written.
type Record struct {
	V    int       `json:"v"`
	ID   string    `json:"id"`
	Seq  uint64    `json:"seq"`
	Time time.Time `json:"time"`
	Draft
}

// Damaged is a file in the log that cannot be used as a record. Seq, ID, Link
// and Task come from the file name; they are empty when the name is not ours.
type Damaged struct {
	File   string `json:"file"`
	Seq    uint64 `json:"seq,omitempty"`
	ID     string `json:"id,omitempty"`
	Link   string `json:"link,omitempty"`
	Task   string `json:"task,omitempty"`
	Reason string `json:"reason"`
	// Blocking is set for a record that a later version may have written: one
	// with another format version or above the size limit. While there is one,
	// this program writes nothing to the project.
	Blocking bool `json:"blocking,omitempty"`
}

var (
	idPattern   = regexp.MustCompile(`^[a-z0-9]{16}$`)
	kindPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,31}$`)
	seqPattern  = regexp.MustCompile(`^([0-9]{12})-`)
	namePattern = regexp.MustCompile(`^([0-9]{12})-([a-z0-9]{16})-([a-z0-9]{16})?-([a-z0-9]{16})?\.json$`)
)

// NewID returns a random ID.
func NewID() string {
	var b [10]byte
	rand.Read(b[:]) // never fails
	return strings.ToLower(base32.StdEncoding.EncodeToString(b[:]))
}

// ValidID reports whether id has the form of an ID. Only such an ID is ever
// used in a path.
func ValidID(id string) bool { return idPattern.MatchString(id) }

func checkID(what, id string) error {
	if !ValidID(id) {
		return fmt.Errorf("%w: %s is not an ID", ErrInvalid, what)
	}
	return nil
}

// validate checks everything that can be checked without the log.
func (d Draft) validate() error {
	invalid := func(what string) error { return fmt.Errorf("%w: %s", ErrInvalid, what) }
	if !kindPattern.MatchString(d.Kind) {
		return invalid("kind")
	}
	if len(d.Key) > maxKey || !utf8.ValidString(d.Key) || strings.HasPrefix(d.Key, readKey) && d.Kind != KindRead {
		return invalid("request key")
	}
	if len(d.Body) > MaxBody {
		return fmt.Errorf("%w: the body has %d bytes, the limit is %d", ErrTooLarge, len(d.Body), MaxBody)
	}
	if !utf8.ValidString(d.Body) {
		return invalid("the body is not UTF-8")
	}
	if len(d.Data) > MaxData {
		return fmt.Errorf("%w: the data has %d bytes, the limit is %d", ErrTooLarge, len(d.Data), MaxData)
	}
	if len(d.Data) > 0 && (!json.Valid(d.Data) || !utf8.Valid(d.Data)) {
		return invalid("the data is not JSON")
	}
	for _, f := range []struct{ what, id string }{{"link", d.Link}, {"task", d.Task}} {
		if f.id != "" && f.id != Self {
			if err := checkID(f.what, f.id); err != nil {
				return err
			}
		}
	}
	if d.ReplyTo != "" {
		if err := checkID("reply_to", d.ReplyTo); err != nil {
			return err
		}
	}
	if d.From.Role == "" {
		return invalid("the sender has no role")
	}
	for _, p := range []Party{d.From, d.To} {
		if p.ID != "" {
			if err := checkID("session", p.ID); err != nil {
				return err
			}
			if p.Role == "" {
				return invalid("a session without a role")
			}
		}
		if len(p.Name) > maxName || !utf8.ValidString(p.Name) {
			return invalid("session name")
		}
		switch p.Role {
		case "", RoleDesigner, RoleImplementer, RoleUser:
		default:
			return invalid("role")
		}
	}
	if d.State != "" {
		if _, ok := transitions[d.State]; !ok {
			return invalid("task state")
		}
		if d.Task == "" {
			return invalid("a task state without a task")
		}
	}
	if d.Kind == KindRead && d.Task != "" {
		return invalid("a read mark is not part of a task")
	}
	if d.Kind == KindAssign && (d.Task == "" || d.State != "") {
		return invalid("an assignment names a task and no state")
	}
	if d.Task == Self || d.Kind == KindAssign {
		if d.Link == "" || d.Link == Self {
			return invalid("a task needs an existing link")
		}
		if d.To.ID == "" {
			return invalid("a task needs a session to go to")
		}
	}
	if (d.Task == Self) != (d.State == StateSent && d.Task != "") {
		return invalid("a new task starts as sent, and only a new task does")
	}
	return nil
}

// resolve replaces Self with the record's own ID.
func (d Draft) resolve(id string) Draft {
	if d.Link == Self {
		d.Link = id
	}
	if d.Task == Self {
		d.Task = id
	}
	return d
}

// sameContent reports whether a stored record is what this draft would have
// become. Session names are left out: a rename does not make a new request.
func (r Record) sameContent(d Draft) bool {
	a, b := r.Draft, d.resolve(r.ID)
	a.From.Name, a.To.Name, b.From.Name, b.To.Name = "", "", "", ""
	x, errX := encode(a)
	y, errY := encode(b)
	return errX == nil && errY == nil && bytes.Equal(x, y)
}

// encode writes v as JSON without the HTML escapes, which would make a stored
// design hard to read and larger.
func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return buf.Bytes(), err
}

// logName is the file name of a record. Link and task are part of it so that a
// file with unreadable content still tells which task it belongs to.
func (r Record) logName() string {
	return fmt.Sprintf("%012d-%s-%s-%s.json", r.Seq, r.ID, r.Link, r.Task)
}

// parseName reads a log file name. Without ok only File is set.
func parseName(name string) (d Damaged, ok bool) {
	d.File = name
	m := namePattern.FindStringSubmatch(name)
	if m == nil {
		return d, false
	}
	d.Seq, _ = strconv.ParseUint(m[1], 10, 64)
	d.ID, d.Link, d.Task = m[2], m[3], m[4]
	return d, d.Seq > 0
}

// decode reads the content of the log file name. Reasons are fixed texts: a
// JSON error would quote the content.
func decode(name string, data []byte) (Record, *Damaged) {
	d, ok := parseName(name)
	bad := func(reason string) (Record, *Damaged) {
		d.Reason = reason
		return Record{}, &d
	}
	if !ok {
		return bad("unexpected file name")
	}
	var head struct {
		V int `json:"v"`
	}
	if !utf8.Valid(data) || json.Unmarshal(data, &head) != nil {
		return bad("not a complete record")
	}
	if head.V > Version {
		d.Blocking = true
		return bad(fmt.Sprintf("unsupported version %d", head.V))
	}
	var r Record
	if head.V != Version || json.Unmarshal(data, &r) != nil {
		return bad("not a complete record")
	}
	// A stored record holds the real ID where the draft had Self.
	draft := r.Draft
	if draft.Task == r.ID {
		draft.Task = Self
	}
	if r.Link == Self || r.Task == Self || r.Time.IsZero() || draft.validate() != nil {
		return bad("a field is not valid")
	}
	if r.logName() != name {
		return bad("the content does not match the file name")
	}
	return r, nil
}
