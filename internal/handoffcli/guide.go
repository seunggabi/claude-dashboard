package handoffcli

import (
	"embed"
	"fmt"
	"io"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// guides are the instructions for the two agents, one file for each role.
//
//go:embed guides
var guides embed.FS

// runGuide prints the instructions for a role. The user tells an agent to run it:
// nothing is ever written into CLAUDE.md or AGENTS.md.
func runGuide(in invocation) (result, error) {
	if len(in.args) != 1 || in.args[0] != string(handoff.RoleDesigner) && in.args[0] != string(handoff.RoleImplementer) {
		return result{}, Invalid("name one role: designer or implementer")
	}
	text, err := guides.ReadFile("guides/" + in.args[0] + ".md")
	if err != nil {
		return result{}, err
	}
	return result{
		data: map[string]string{"role": in.args[0], "guide": string(text)},
		text: func(w io.Writer) { fmt.Fprint(w, string(text)) },
	}, nil
}
