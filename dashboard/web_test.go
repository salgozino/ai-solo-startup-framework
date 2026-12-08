package dashboard

import (
	"encoding/json"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/salgozino/ai-solo-startup-framework/core/swarm"
)

func dict(t *testing.T, lang string) map[string]string {
	t.Helper()
	b, err := fs.ReadFile(webFS, "web/i18n/"+lang+".json")
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]string
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("%s.json: %v", lang, err)
	}
	return d
}

func TestI18n_EnglishAndSpanishHaveTheSameKeys(t *testing.T) {
	en, es := dict(t, "en"), dict(t, "es")
	var missing []string
	for k := range en {
		if _, ok := es[k]; !ok {
			missing = append(missing, "es lacks "+k)
		}
	}
	for k := range es {
		if _, ok := en[k]; !ok {
			missing = append(missing, "en lacks "+k)
		}
	}
	for k, v := range en {
		if strings.TrimSpace(v) == "" || strings.TrimSpace(es[k]) == "" {
			missing = append(missing, "empty text for "+k)
		}
		// the same placeholders on both sides
		re := regexp.MustCompile(`\{\w+\}`)
		a, b := re.FindAllString(v, -1), re.FindAllString(es[k], -1)
		sort.Strings(a)
		sort.Strings(b)
		if strings.Join(a, ",") != strings.Join(b, ",") {
			missing = append(missing, "placeholders differ for "+k)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("dictionaries differ:\n%s", strings.Join(missing, "\n"))
	}
}

func TestI18n_EveryKeyTheAppUsesExists(t *testing.T) {
	en := dict(t, "en")
	keyRe := regexp.MustCompile(`\bt\('([a-z][\w.]*)'`)
	i18nAttr := regexp.MustCompile(`data-i18n="([\w.]+)"`)
	var missing []string
	fs.WalkDir(webFS, "web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".html")) {
			return err
		}
		b, _ := fs.ReadFile(webFS, p)
		for _, re := range []*regexp.Regexp{keyRe, i18nAttr} {
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				if strings.HasSuffix(m[1], ".") {
					continue // a prefix completed at run time: checked below
				}
				if _, ok := en[m[1]]; !ok {
					missing = append(missing, p+": "+m[1])
				}
			}
		}
		return nil
	})
	// keys built at run time from the kernel's vocabulary
	for _, s := range []string{swarm.StPending, swarm.StRunning, swarm.StWaiting, swarm.StReview, swarm.StApproval, swarm.StDone, swarm.StFailed, swarm.StCanceled} {
		if _, ok := en["status."+s]; !ok {
			missing = append(missing, "status."+s)
		}
	}
	for _, s := range []string{swarm.StDone, swarm.StFailed, swarm.StCanceled} {
		if _, ok := en["outcome."+s]; !ok {
			missing = append(missing, "outcome."+s)
		}
	}
	for _, s := range []string{StateRunning, StatePaused, StateInterrupted, StateFinished} {
		if _, ok := en["state."+s]; !ok {
			missing = append(missing, "state."+s)
		}
	}
	for _, k := range []string{swarm.LimitCost, swarm.LimitWall} {
		if _, ok := en["gate.budget."+k]; !ok {
			missing = append(missing, "gate.budget."+k)
		}
	}
	for _, ev := range []string{swarm.EvSwarmStarted, swarm.EvSwarmFinished, swarm.EvSwarmPaused, swarm.EvSwarmResumed,
		swarm.EvBudgetExtended, swarm.EvBudgetDenied, swarm.EvPlanProposed, swarm.EvPlanRejected, swarm.EvPlanOverlap,
		swarm.EvTaskCreated, swarm.EvAgentSpawned, swarm.EvTurnStarted, swarm.EvTurnEnded, swarm.EvTurnUsage,
		swarm.EvTaskWaiting, swarm.EvTaskInReview, swarm.EvTaskRework, swarm.EvTaskNudged, swarm.EvTaskCompleted,
		swarm.EvTaskFailed, swarm.EvTaskCanceled, swarm.EvReviewVerdict, swarm.EvMessageSent, swarm.EvNoteInjected,
		swarm.EvApprovalRequired, swarm.EvApprovalGranted, swarm.EvApprovalDenied, swarm.EvActionExecuted,
		swarm.EvActionDenied, swarm.EvActionFailed, swarm.EvToolDenied, swarm.EvNotifySent, swarm.EvNotifyFailed,
		swarm.EvWorkspaceError, swarm.EvWorkspaceUnowned, swarm.EvBranchProposed, swarm.EvDelivered, swarm.EvDeliveryFailed, "turn.interrupted", "swarm.recovered"} {
		if _, ok := en["ev."+ev]; !ok {
			missing = append(missing, "ev."+ev)
		}
	}
	if len(missing) > 0 {
		t.Errorf("keys without a translation:\n%s", strings.Join(missing, "\n"))
	}
}
