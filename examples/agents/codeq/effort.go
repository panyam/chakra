package codeq

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/connection"
	"github.com/panyam/chakra/eval"
	"github.com/panyam/chakra/examples/agents/common"
)

// effortStageName names the stage each effort step installs, so the next
// step can take it out.
const effortStageName = "codeq.effort"

// effortPolicy picks one model call's effort from the turn so far. Empty
// leaves the connection's own setting.
type effortPolicy func(agent.StepInfo) string

// fixed asks for the same effort on every call.
func fixed(e string) effortPolicy { return func(agent.StepInfo) string { return e } }

// highOnRepair asks for low effort until the answer check has refused an
// answer in this turn, and high on every call after that. A first draft
// needs little thought, and a repair needs more (#375).
func highOnRepair(info agent.StepInfo) string {
	for _, m := range info.Turn {
		if m.Text == rowsOnly {
			return agent.EffortHigh
		}
	}
	return agent.EffortLow
}

// effortStage sets each call's effort from p. It is a request stage, since
// an effort is a choice about one call and joins no record.
func effortStage(p effortPolicy) agent.StepStage {
	return agent.StepStage{
		Name:  effortStageName,
		Scope: agent.ScopeRequest,
		Run: func(_ context.Context, info agent.StepInfo, v agent.StepView) (agent.StepView, error) {
			v.Generation.Effort = p(info)
			return v, nil
		},
	}
}

// withEffort returns cfg with p's stage in place of any earlier effort
// stage.
func withEffort(cfg agent.RunnerConfig, p effortPolicy) agent.RunnerConfig {
	stages := slices.DeleteFunc(slices.Clone(cfg.StepStages), func(s agent.StepStage) bool { return s.Name == effortStageName })
	cfg.StepStages = append(stages, effortStage(p))
	return cfg
}

// effortLevels are the levels the effort ladder asks for when it can't
// tell what the run's provider sends. The lowest is "minimal" rather than
// agent.EffortNone, since Gemini 3.5 Flash-Lite refuses none and takes
// minimal, as OpenAI's reasoning models do. The scripted stand-in reports
// these.
var effortLevels = []string{"minimal", agent.EffortLow, agent.EffortHigh}

// effortCandidates are every level the ladder can give a row, lowest first.
// Gemini sends minimal and no max. Anthropic's SDK provider sends max and
// no minimal.
var effortCandidates = []string{"minimal", agent.EffortLow, agent.EffortHigh, "max"}

// ladderLevels is the levels the ladder gives a row on p: each candidate p
// sends. It falls back to effortLevels when p is nil or lacks low or high,
// which high on repair needs. The first step then checks the provider and
// fails with one error that names what it lacks.
func ladderLevels(p agent.Provider) []string {
	if p == nil {
		return effortLevels
	}
	sends := agent.CapabilitiesOf(p).Effort
	if !slices.Contains(sends, agent.EffortLow) || !slices.Contains(sends, agent.EffortHigh) {
		return effortLevels
	}
	return slices.DeleteFunc(slices.Clone(effortCandidates), func(e string) bool { return !slices.Contains(sends, e) })
}

// EffortLadder runs codeq's full agent, every step of Ladder, under one
// effort policy per step (#375). The first step keeps the connection's own
// effort. Then comes one step per level the run's provider sends, of
// minimal, low, high and max (#403). Right after the lowest level come two
// split steps at that level, where code joins the answers of smaller
// questions (#423). The second makes its plan calls at high. High on repair and effort by tag come last. Each later
// step replaces the policy before it, so a row compares two policies rather
// than adding one. Run it with make exercise LADDER=effort, on a connection
// that sends at least low and high, such as a gemini or anthropic one.
func EffortLadder(ctx context.Context) (eval.Ladder, func(), error) {
	m, _ := common.ModelOf(ctx)
	return effortLadderFor(ctx, m.Provider)
}

// effortLadderFor builds the effort ladder for a run on p. A nil p gets the
// rows of effortLevels.
func effortLadderFor(ctx context.Context, p agent.Provider) (eval.Ladder, func(), error) {
	levels := ladderLevels(p)
	l, stop, err := Ladder(ctx)
	if err != nil {
		return eval.Ladder{}, nil, err
	}
	agentSteps := l.Steps
	full := func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) {
		if missing := slices.DeleteFunc(slices.Clone(levels), func(e string) bool {
			return slices.Contains(agent.CapabilitiesOf(cfg.Provider).Effort, e)
		}); len(missing) > 0 {
			return cfg, fmt.Errorf("the effort ladder asks for %s, and this connection's provider doesn't send %s", strings.Join(levels, ", "), strings.Join(missing, ", "))
		}
		for _, s := range agentSteps {
			if s.Configure == nil {
				continue
			}
			next, err := s.Configure(cfg)
			if err != nil {
				return cfg, fmt.Errorf("%s: %w", s.Name, err)
			}
			cfg = next
		}
		return cfg, nil
	}
	policy := func(p effortPolicy) func(agent.RunnerConfig) (agent.RunnerConfig, error) {
		return func(cfg agent.RunnerConfig) (agent.RunnerConfig, error) { return withEffort(cfg, p), nil }
	}
	l.Name = "codeq effort"
	root, err := Fixture()
	if err != nil {
		stop()
		return eval.Ladder{}, nil, err
	}
	ix, err := Load(root)
	if err != nil {
		stop()
		return eval.Ladder{}, nil, err
	}
	l.Steps = []eval.Step{{Name: "connection's effort", Configure: full}}
	for i, e := range levels {
		step := eval.Step{Name: "effort " + e, Configure: policy(fixed(e))}
		if i == 1 {
			// The split steps set their own driver, so the step after them
			// goes back to one turn per case.
			step.Driver = eval.RunScenario
		}
		l.Steps = append(l.Steps, step)
		if i == 0 {
			// The split steps run at the lowest level. The second plans at
			// high, so its row shows whether the plan or the walk fails.
			l.Steps = append(l.Steps,
				eval.Step{Name: "split at " + e, Configure: policy(fixed(e)), Driver: splitStep(ix.Rows(), e)},
				eval.Step{Name: "split, plans at high", Configure: policy(fixed(e)), Driver: splitStep(ix.Rows(), agent.EffortHigh)})
		}
	}
	l.Steps = append(l.Steps, eval.Step{Name: "high on repair", Configure: policy(highOnRepair)})
	rows, err := readEffortRows()
	if err != nil {
		stop()
		return eval.Ladder{}, nil, err
	}
	l.Steps = append(l.Steps, eval.Step{Name: "effort by tag", Configure: policy(byTag(rows, levels))})
	return l, stop, nil
}

// effortRowsFile holds rows from an earlier run of the effort ladder, one
// per step and tag, for the effort-by-tag step (#416). The rows come from
// another run than the one they steer, so the step isn't graded on the
// answers it learned from. make effort-rows writes it.
const effortRowsFile = "testdata/effort-rows.json"

//go:embed testdata/effort-rows.json
var effortRowsJSON []byte

func readEffortRows() ([]connection.Row, error) {
	var rows []connection.Row
	if err := json.Unmarshal(effortRowsJSON, &rows); err != nil {
		return nil, fmt.Errorf("codeq: %s: %w", effortRowsFile, err)
	}
	return rows, nil
}

// byTagLambda is how many points of pass rate a dollar per question is
// worth. A cent per question then weighs 0.05, which breaks a tie in pass
// rate toward the cheaper effort and never outweighs one case in a tag of
// nine.
const byTagLambda = 5

// byTag picks each call's effort with a TableRouter over rows, by the
// question's tag. The router routes between the ladder's fixed-effort
// steps, named as the rows name them, such as "effort low", and the best
// one's level is the call's effort. A question with no tag, or no rows,
// leaves the connection's effort.
func byTag(rows []connection.Row, levels []string) effortPolicy {
	conns := map[string]connection.Config{}
	for _, e := range levels {
		conns["effort "+e] = connection.Config{}
	}
	r := connection.TableRouter{Rows: rows, Connections: conns}
	return func(info agent.StepInfo) string {
		tag := questionTag(info.Turn)
		if tag == "" {
			return ""
		}
		best, _ := r.Route(context.Background(), connection.Request{Tags: []string{tag}, Lambda: byTagLambda})
		if len(best) == 0 {
			return ""
		}
		return strings.TrimPrefix(best[0], "effort ")
	}
}

// questionTag is the tag of the question the turn asks, or "".
func questionTag(turn []agent.Message) string {
	for _, m := range turn {
		if m.Role != agent.RoleUser {
			continue
		}
		for _, q := range questions {
			if strings.Contains(m.Text, q.text) {
				return q.tag
			}
		}
	}
	return ""
}
