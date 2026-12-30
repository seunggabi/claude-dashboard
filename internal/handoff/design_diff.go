package handoff

import (
	"fmt"
	"slices"
)

// TextChange is a text before and after.
type TextChange struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

// DesignDiff is what changed from one version of a design to another.
type DesignDiff struct {
	From string `json:"from"`
	To   string `json:"to"`

	Goal              *TextChange `json:"goal,omitempty"` // nil if it is the same
	ConditionsAdded   []Condition `json:"conditions_added,omitempty"`
	ConditionsRemoved []Condition `json:"conditions_removed,omitempty"`
	PathsAdded        []string    `json:"paths_added,omitempty"`
	PathsRemoved      []string    `json:"paths_removed,omitempty"`
	// Other names what else changed: sections, "Attachments", or "Other text"
	// when the texts differ in nothing named here.
	Other []string `json:"other,omitempty"`
}

// DiffDesigns compares two versions of one design. A reworded condition is one
// removed and one added.
func DiffDesigns(a, b DesignVersion) (DesignDiff, error) {
	if a.Design != b.Design {
		return DesignDiff{}, fmt.Errorf("%w: %s and %s are versions of different designs", ErrInvalid, a.ID, b.ID)
	}
	d := DesignDiff{
		From: a.ID, To: b.ID,
		ConditionsAdded: missing(b.Conditions, a.Conditions), ConditionsRemoved: missing(a.Conditions, b.Conditions),
		PathsAdded: missing(b.Paths, a.Paths), PathsRemoved: missing(a.Paths, b.Paths),
	}
	if a.Goal != b.Goal {
		d.Goal = &TextChange{a.Goal, b.Goal}
	}
	if a.OutOfScope != b.OutOfScope {
		d.Other = append(d.Other, SectionOutOfScope)
	}
	if a.Commands != b.Commands {
		d.Other = append(d.Other, SectionCommands)
	}
	if !slices.Equal(a.Attachments, b.Attachments) || !slices.Equal(a.Excluded, b.Excluded) {
		d.Other = append(d.Other, "Attachments")
	}
	if a.Body != b.Body && d.Goal == nil && len(d.ConditionsAdded)+len(d.ConditionsRemoved)+len(d.PathsAdded)+len(d.PathsRemoved)+len(d.Other) == 0 {
		d.Other = []string{"Other text"}
	}
	return d, nil
}

// missing returns what is in list and not in other.
func missing[T comparable](list, other []T) []T {
	var out []T
	for _, x := range list {
		if !slices.Contains(other, x) {
			out = append(out, x)
		}
	}
	return out
}
