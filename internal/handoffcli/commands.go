package handoffcli

// commands maps "noun" or "noun verb" to its command.
var commands = map[string]command{
	"sessions": {summary: "List the sessions that can be linked", withoutEnable: true, run: runSessions},
	"whoami":   {summary: "Show the session this is run from", withoutEnable: true, run: runWhoami},
	"enable":   {summary: "Turn handoff on for this project", withoutEnable: true, run: runEnable},
	"disable":  {summary: "Turn handoff off and keep the records", withoutEnable: true, run: runDisable},

	"design template": {summary: "Print an empty design to fill in", run: runDesignTemplate},
	"design save": {args: "[<previous>] [--attach <file>] [--key <key>]", summary: "Save the design on stdin, as the next version of <previous>",
		run: runDesignSave},
	"design show":    {args: "[<version>]", summary: "Show one version, or list all designs", run: runDesignShow},
	"design diff":    {args: "<version> <version>", summary: "Show what changed between two versions", run: runDesignDiff},
	"design approve": {args: "<version> [--told-by-user]", summary: "Approve exactly this version", run: runDesignApprove},
	"design preview": {args: "<version> [<target>]", summary: "Show what would be sent to whom, send nothing", run: runDesignPreview},
	"design send":    {args: "<version> [<target>]", summary: "Send an approved version as a task", run: runDesignSend},
	"task wait":      {args: "[<task>] [--timeout <time>]", summary: "Wait for a task to accept, or for an answer to <task>; 90s by default", run: runTaskWait},
	"task show":      {args: "<task>", summary: "Show a task with the design it was sent with", run: runTaskShow},
	"task accept":    {args: "<task> [--head <commit>]", summary: "Start the work on a task", run: runTaskAccept},
	"task reject":    {args: "<task>", summary: "Decline a task, with the reason on stdin", run: runTaskReject},
	"task progress":  {args: "<task>", summary: "Report the current step (first line of stdin) and what is left", run: runTaskProgress},
	"task ask":       {args: "<task>", summary: "Pause the task with a question on stdin", run: runTaskAsk},
	"task answer":    {args: "<question>", summary: "Answer a question, with the text on stdin", run: runTaskAnswer},
	"task block":     {args: "<task>", summary: "Stop: the failed step (first line of stdin) and what is needed", run: runTaskBlock},
	"task resolve":   {args: "<task>", summary: "Go on after a blocker, with what was done on stdin", run: runTaskResolve},
	"task template":  {args: "<task>", summary: "Print the form for the result of a task", run: runTaskTemplate},
	"task submit":    {args: "<task>", summary: "Give the result on stdin to the designer for review", run: runTaskSubmit},
	"task reviews":   {summary: "List the results that wait for your review; outside tmux those of all sessions", run: runTaskReviews},
	"task cancel":    {args: "<task>", summary: "Take back a task that was not accepted yet", run: runTaskCancel},

	"link create":  {args: "<designer> <implementer>", summary: "Link a Codex and a Claude session", run: runLinkCreate},
	"link status":  {args: "[<link>] [--all]", summary: "Show the links (--all: closed ones too)", run: runLinkStatus},
	"link confirm": {args: "<link>", summary: "Use a link again after a tmux restart", run: runLinkConfirm},
	"link pause":   {args: "<link>", summary: "Stop new deliveries over a link", run: runLinkPause},
	"link resume":  {args: "<link>", summary: "End your pause of a link", run: runLinkResume},
	"link close":   {args: "<link>", summary: "End a link for good, keep its records", run: runLinkClose},
}
