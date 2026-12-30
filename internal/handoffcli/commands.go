package handoffcli

// commands maps "noun" or "noun verb" to its command.
var commands = map[string]command{
	"sessions": {summary: "List the sessions that can be linked", withoutEnable: true, run: runSessions},
	"whoami":   {summary: "Show the session this is run from", withoutEnable: true, run: runWhoami},
	"enable":   {summary: "Turn handoff on for this project", withoutEnable: true, run: runEnable},
	"disable":  {summary: "Turn handoff off and keep the records", withoutEnable: true, run: runDisable},

	"link create":  {args: "<designer> <implementer>", summary: "Link a Codex and a Claude session", run: runLinkCreate},
	"link status":  {args: "[<link>] [--all]", summary: "Show the links (--all: closed ones too)", run: runLinkStatus},
	"link confirm": {args: "<link>", summary: "Use a link again after a tmux restart", run: runLinkConfirm},
	"link pause":   {args: "<link>", summary: "Stop new deliveries over a link", run: runLinkPause},
	"link resume":  {args: "<link>", summary: "End your pause of a link", run: runLinkResume},
	"link close":   {args: "<link>", summary: "End a link for good, keep its records", run: runLinkClose},
}
