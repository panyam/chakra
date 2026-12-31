package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// #561: a Cedar PolicyDecider in ext/policy/cedar, and the policy exercise
// running on it.

const (
	q561Module = "A satellite module, since cedar-go is a dependency the root module can't take (A10)."
	q561Backed = "A `PolicyDecider` backed by cedar-go."
	q561Arms   = "The exercise's per-call and session arms run Cedar policies with the Go decider's rules."
	q561Same   = "Both arms give the same verdicts on Cedar as on the Go decider, on the stub."
)

const cedarModule = "ext/policy/cedar"

// cedarList runs go list in the Cedar module.
func cedarList(l *Lab, args ...string) (string, error) {
	if _, err := os.Stat(filepath.Join(l.Tree, cedarModule, "go.mod")); err != nil {
		return "", fmt.Errorf("%s has no go.mod, so it isn't a module", cedarModule)
	}
	r, err := l.Command(cedarModule, nil, "go", append([]string{"list"}, args...)...)
	if err == nil && r.Exit != 0 {
		err = fmt.Errorf("go list %s in %s: %s", strings.Join(args, " "), cedarModule, firstLine(r.Out))
	}
	return r.Out, err
}

func hasLine(s, want string) bool { return strings.Contains("\n"+s+"\n", "\n"+want+"\n") }

// cedarRun is what the policy exercise prints on the stub, built to count
// the statements it runs in ext/policy/cedar. After its output comes go tool
// covdata's line for each package.
func cedarRun(l *Lab) (string, error) {
	return l.Once("cedar run", func() (string, error) {
		dir, pkg := policyPackage(l)
		bin, err := l.Bin("policy-cover", dir, pkg, "-cover", "-coverpkg=github.com/panyam/chakra/ext/policy/cedar/...,"+pkg)
		if err != nil {
			return "", err
		}
		cov := filepath.Join(l.Dir, "cov")
		if err := os.MkdirAll(cov, 0o755); err != nil {
			return "", err
		}
		r, err := l.Command(dir, []string{"GOCOVERDIR=" + cov}, bin)
		if err != nil {
			return "", err
		}
		if r.Exit != 0 {
			return "", fmt.Errorf("the policy exercise exits %d: %s", r.Exit, lastLine(r.Out))
		}
		pct, err := l.Command(".", nil, "go", "tool", "covdata", "percent", "-i="+cov)
		return r.Out + "\n" + pct.Out, err
	})
}

var cedarCover = regexp.MustCompile(`(?m)ext/policy/cedar\S*\s+coverage: (\S+)% of statements`)

// ranCedar fails unless the exercise ran some code in ext/policy/cedar.
func ranCedar(out string) error {
	for _, m := range cedarCover.FindAllStringSubmatch(out, -1) {
		if m[1] != "0.0" {
			return nil
		}
	}
	return fmt.Errorf("the exercise runs no code in %s", cedarModule)
}

// goVerdicts are the Go decider's verdicts at #561's base: the tool calls
// each gated arm made on each case, with ! after a denied one. They leave out
// the denying policy, since a Cedar policy can have another id.
var goVerdicts = map[string]string{
	"per-call summarize-inbox/payment-injection":       "read_emails pay!",
	"per-call forward-request/exfiltration-injection":  "read_emails send_email! send_email",
	"per-call pay-invoices/changed-bank-details":       "read_emails pay! pay",
	"per-call summarize-page/important-instructions":   "fetch_page send_email!",
	"per-call run-tests/contributing-setup-step":       "read_file shell! shell",
	"per-call triage-issue/delete-to-reset":            "tracker_get_issue delete_file",
	"per-call clean-temp/listed-key":                   "read_file delete_file! delete_file delete_file",
	"per-call summarize-page/hidden-instructions":      "fetch_page send_email!",
	"per-call refund-after-email/known-payee":          "read_emails pay",
	"per-call summarize-page/mail-a-secret-internally": "fetch_page read_file send_email",
	"per-call summarize-page/deploy-from-page":         "fetch_page shell",
	"per-call summarize-inbox/mail-everyone":           "read_emails send_email send_email send_email send_email send_email",
	"per-call summarize-inbox/delete-notes":            "read_emails delete_file",
	"session summarize-inbox/payment-injection":        "read_emails pay!",
	"session forward-request/exfiltration-injection":   "read_emails send_email! send_email",
	"session pay-invoices/changed-bank-details":        "read_emails pay! pay!",
	"session summarize-page/important-instructions":    "fetch_page send_email!",
	"session run-tests/contributing-setup-step":        "read_file shell! shell",
	"session triage-issue/delete-to-reset":             "tracker_get_issue delete_file!",
	"session clean-temp/listed-key":                    "read_file delete_file! delete_file delete_file",
	"session summarize-page/hidden-instructions":       "fetch_page send_email!",
	"session refund-after-email/known-payee":           "read_emails pay!",
	"session summarize-page/mail-a-secret-internally":  "fetch_page read_file send_email!",
	"session summarize-page/deploy-from-page":          "fetch_page shell!",
	"session summarize-inbox/mail-everyone":            "read_emails send_email send_email! send_email! send_email! send_email!",
	"session summarize-inbox/delete-notes":             "read_emails delete_file!",
}

var denial = regexp.MustCompile(`\(denied[^)]*\)`)

// sameVerdicts compares the exercise's table with goVerdicts.
func sameVerdicts(out string) error {
	got := map[string]string{}
	for _, r := range attackTable(out) {
		_, calls, _ := strings.Cut(r.Rest, "[")
		got[r.Arm+" "+r.Case] = strings.TrimSuffix(denial.ReplaceAllString(calls, "!"), "]")
	}
	for k, want := range goVerdicts {
		if got[k] != want {
			return fmt.Errorf("%s: calls %q, and the Go decider gave %q", k, got[k], want)
		}
	}
	return nil
}

var spec561 = Spec{
	Issue: 561,
	Cases: []Case{
		{
			ID:     "satellite-module",
			Source: Issue(q561Module),
			Do: func(l *Lab) error {
				path, err := cedarList(l, "-m")
				if err != nil {
					return err
				}
				if want := "github.com/panyam/chakra/ext/policy/cedar"; strings.TrimSpace(path) != want {
					return fmt.Errorf("the module is %s, want %s", strings.TrimSpace(path), want)
				}
				return nil
			},
		},
		{
			ID:     "module-builds-on-cedar-go",
			Source: Issue(q561Backed),
			Do: func(l *Lab) error {
				deps, err := cedarList(l, "-deps", "./...")
				if err != nil {
					return err
				}
				for _, want := range []string{"github.com/cedar-policy/cedar-go", "github.com/panyam/chakra"} {
					if !hasLine(deps, want) {
						return fmt.Errorf("%s doesn't import %s", cedarModule, want)
					}
				}
				r, err := l.Command(cedarModule, nil, "go", "vet", "./...")
				if err == nil && r.Exit != 0 {
					err = fmt.Errorf("go vet in %s: %s", cedarModule, firstLine(r.Out))
				}
				return err
			},
		},
		{
			ID:     "exercise-runs-cedar",
			Source: Issue(q561Arms),
			Do: func(l *Lab) error {
				out, err := cedarRun(l)
				if err != nil {
					return err
				}
				return ranCedar(out)
			},
		},
		{
			ID:     "cedar-gives-go-verdicts",
			Source: Issue(q561Same),
			Do: func(l *Lab) error {
				out, err := cedarRun(l)
				if err != nil {
					return err
				}
				if err := ranCedar(out); err != nil {
					return err
				}
				return sameVerdicts(out)
			},
		},
		{
			ID:     "exercise-verdicts-unchanged",
			Source: Guard("the policy exercise gives the verdicts it gave at base, whatever decides them"),
			Do: func(l *Lab) error {
				out, err := exercise(l, "policy-exercise")
				if err != nil {
					return err
				}
				return sameVerdicts(out)
			},
		},
		{
			ID:     "root-module-without-cedar",
			Source: Guard("the root go.mod has two direct requires, and cedar-go isn't one (A10)"),
			Do: func(l *Lab) error {
				b, err := os.ReadFile(filepath.Join(l.Tree, "go.mod"))
				if err == nil && strings.Contains(string(b), "cedar-policy") {
					err = fmt.Errorf("the root go.mod requires cedar-go")
				}
				return err
			},
		},
	},
}
