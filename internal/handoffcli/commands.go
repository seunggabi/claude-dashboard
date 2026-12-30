package handoffcli

// commands maps "noun" or "noun verb" to its command.
var commands = map[string]command{
	"sessions": {summary: "List the sessions that can be linked", run: runSessions},
	"whoami":   {summary: "Show the session this is run from", run: runWhoami},
}
