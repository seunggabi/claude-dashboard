package handoffcli

import (
	"crypto/sha256"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

const (
	defaultOlder = 30 * 24 * time.Hour
	maxDays      = 36500
)

var planPattern = regexp.MustCompile(`^([0-9]{1,15})-[0-9a-f]{16}$`)

// planName names a plan by its time limit and the records in it. The same name
// can only stand for the same records, so nothing has to be stored between the
// preview and the run.
func planName(p handoff.Plan) string {
	h := sha256.New()
	for _, r := range p.Records {
		fmt.Fprintln(h, r.ID)
	}
	return fmt.Sprintf("%d-%x", p.Before.UnixMilli(), h.Sum(nil)[:8])
}

// age reads a time such as 30d or 12h.
func age(option, s string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n >= 0 && n <= maxDays {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	} else if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return d, nil
	}
	return 0, Invalid("%s needs a time such as 30d or 12h, not %q", option, s)
}

func runPrunePreview(in invocation) (result, error) {
	if err := noEmpty(in.args); err != nil {
		return result{}, err
	}
	args, value, set, err := valueOption(in.args, "--older")
	if err != nil {
		return result{}, err
	}
	older := defaultOlder
	if set {
		if older, err = age("--older", value); err != nil {
			return result{}, err
		}
	}
	if err := noMore(args); err != nil {
		return result{}, err
	}
	if err := pruner(in); err != nil {
		return result{}, err
	}
	// The name of the plan has whole milliseconds, and no sign.
	plan, err := in.store.PrunePlan(time.UnixMilli(max(0, time.Now().Add(-older).UnixMilli())).UTC())
	if err != nil {
		return result{}, err
	}
	records, name := infos(plan.Records), planName(plan)
	return result{
		data: map[string]any{"plan": name, "before": plan.Before, "records": records, "unread": plan.Unread},
		text: func(w io.Writer) {
			before := plan.Before.Local().Format(time.DateTime)
			if len(records) == 0 {
				fmt.Fprintf(w, "Nothing to remove from before %s.\n", before)
				return
			}
			writeRecords(w, records)
			fmt.Fprintf(w, "%d records from before %s can be removed. Nothing was removed yet.\n", len(records), before)
			if plan.Unread > 0 {
				fmt.Fprintf(w, "%d of them, of tasks that are over, were never marked as read.\n", plan.Unread)
			}
			fmt.Fprintf(w, "Remove exactly these with: claude-dashboard handoff prune run %s\n", name)
		},
	}, nil
}

func runPruneRun(in invocation) (result, error) {
	args, _, err := options(in.args)
	if err != nil {
		return result{}, err
	}
	if len(args) != 1 {
		return result{}, Invalid("name the plan that \"handoff prune preview\" printed")
	}
	if err := noEmpty(args); err != nil {
		return result{}, err
	}
	m := planPattern.FindStringSubmatch(args[0])
	if m == nil {
		return result{}, Invalid("%q is not a plan of \"handoff prune preview\"", args[0])
	}
	if err := pruner(in); err != nil {
		return result{}, err
	}
	before, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return result{}, err
	}
	plan, err := in.store.PrunePlan(time.UnixMilli(before).UTC())
	if err != nil {
		return result{}, err
	}
	if planName(plan) != args[0] {
		return result{}, Conflict("nothing was removed: the records to remove are not those of the preview any more; make a new one")
	}
	// The store compares the records once more under its lock.
	if err := in.store.Prune(plan); err != nil {
		return result{}, err
	}
	removed := make([]string, len(plan.Records))
	for i, r := range plan.Records {
		removed[i] = r.ID
	}
	return result{
		data: map[string]any{"removed": removed},
		text: func(w io.Writer) { fmt.Fprintf(w, "%d records were removed.\n", len(removed)) },
	}, nil
}

func pruner(in invocation) error {
	who, err := currentActor(in.ctx)
	if err == nil && !who.user {
		err = userOnly("remove records")
	}
	return err
}
