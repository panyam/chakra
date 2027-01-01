package practice_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/chakra/practice"
)

// eyes is a stub judge that says it takes pictures.
type eyes struct{ *chakratest.StubProvider }

func (eyes) ProviderCapabilities() agent.Capabilities {
	return agent.Capabilities{Media: []string{agent.PartImage}}
}

func judge(answers ...string) eyes {
	var turns []chakratest.StubTurn
	for _, a := range answers {
		turns = append(turns, chakratest.StubTurn{Text: a})
	}
	return eyes{chakratest.NewStubProvider(turns...)}
}

var picture = agent.Part{Type: agent.PartImage, MimeType: "image/png", Data: "iVBO"}

func take(context.Context) (agent.Part, error) { return picture, nil }

const (
	fine   = `{"evidence":"All inside.","crosses":"","covered":""}`
	broken = `{"evidence":"One is out.","crosses":"Statistics","covered":""}`
)

func TestABrokenScreenGoesBackUntilItIsFixed(t *testing.T) {
	j := judge(broken, fine)
	check, err := practice.Screenshot(practice.ScreenshotConfig{Take: take, Judge: j})
	if err != nil {
		t.Fatal(err)
	}
	res, err := run(t, context.Background(), 0, practice.Practice{Name: "looks-right", Check: check})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Messages) != 3 || len(res.Unverified) != 0 {
		t.Fatalf("messages = %+v, unverified = %q, want one refusal and then a pass", res.Messages, res.Unverified)
	}
	note := res.Messages[1].Text
	if !strings.Contains(note, "\"Statistics\" sticks out of its box") || !strings.Contains(note, "Keep everything") {
		t.Errorf("the agent read %q", note)
	}
	for _, m := range res.Messages {
		if len(m.Parts) > 0 {
			t.Errorf("the picture is in the agent's record: %+v", m)
		}
	}
	for i, req := range j.Requests() {
		if len(req.Messages) != 1 || len(req.Messages[0].Parts) != 1 || req.Messages[0].Parts[0] != picture {
			t.Errorf("judge call %d got %+v, want the picture", i+1, req.Messages)
		}
		if strings.Contains(req.Instructions+req.Messages[0].Text, "fix it") {
			t.Errorf("judge call %d got the request too: %+v", i+1, req)
		}
	}
}

func TestALayoutThatStaysBrokenIsUnverified(t *testing.T) {
	j := judge(broken, broken, broken, broken)
	check, err := practice.Screenshot(practice.ScreenshotConfig{Take: take, Judge: j})
	if err != nil {
		t.Fatal(err)
	}
	res, err := run(t, context.Background(), 0, practice.Practice{Name: "looks-right", Check: check, MaxRefusals: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Requests()) != 3 || len(res.Unverified) != 1 || !strings.Contains(res.Unverified[0], "sticks out") {
		t.Errorf("%d judge calls and unverified %q, want 3 and the finding", len(j.Requests()), res.Unverified)
	}
}

// Nobody looked, or nobody understood the answer. That isn't a pass, and the
// agent can't fix it, so it isn't sent back either.
func TestAScreenNobodyCouldJudgeIsUnverified(t *testing.T) {
	noBrowser := func(context.Context) (agent.Part, error) { return agent.Part{}, errors.New("no Chrome here") }
	for _, tc := range []struct {
		name string
		take func(context.Context) (agent.Part, error)
		j    eyes
		want string
	}{
		{"no screenshot", noBrowser, judge(fine), "no Chrome here"},
		{"the judge fails", take, eyes{chakratest.NewStubProvider(chakratest.StubTurn{Err: errors.New("503")})}, "503"},
		{"prose", take, judge("Looks good to me!"), "isn't the JSON"},
		{"no verdict", take, judge(`{"evidence":"no screenshot was provided"}`), "no verdict"},
		{"half a verdict", take, judge(`{"evidence":"","crosses":""}`), "no verdict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check, err := practice.Screenshot(practice.ScreenshotConfig{Take: tc.take, Judge: tc.j})
			if err != nil {
				t.Fatal(err)
			}
			res, err := run(t, context.Background(), 0, practice.Practice{Name: "looks-right", Check: check})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Messages) != 1 || len(res.Unverified) != 1 || !strings.Contains(res.Unverified[0], tc.want) {
				t.Errorf("messages = %+v, unverified = %q, want %q", res.Messages, res.Unverified, tc.want)
			}
		})
	}
}

func TestBothFaultsAreReported(t *testing.T) {
	check, err := practice.Screenshot(practice.ScreenshotConfig{Take: take, Judge: judge(`{"evidence":"","crosses":"Save","covered":"Name"}`)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := check(context.Background(), agent.TurnEndInfo{})
	if err != nil || res.OK || !strings.Contains(res.Report, `"Save" sticks out`) || !strings.Contains(res.Report, `covers the text of "Name"`) {
		t.Errorf("got %+v, %v", res, err)
	}
}

func TestScreenshotRefusesAJudgeThatCantSee(t *testing.T) {
	for name, cfg := range map[string]practice.ScreenshotConfig{
		"no images": {Take: take, Judge: chakratest.NewStubProvider()},
		"no judge":  {Take: take},
		"no take":   {Judge: judge()},
	} {
		if _, err := practice.Screenshot(cfg); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
