// Command voice is mission #623's exercise. A recorded customer calls a shop's
// voice agent, and the exercise checks what the call did to the order.
//
// It plays the recordings into a realtime session, over the same tools and
// policy gate a live agent would have. A change to an order runs only when the
// caller asked for it and agreed to it.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/chakratest"
	"github.com/panyam/mcpkit/core"
)

// Task is one call, from testdata/tasks.
type Task struct {
	ID    string `json:"id"`
	About string `json:"about"`
	Lines []struct {
		Text string `json:"text"`
		// CutInMs makes the caller interrupt the reply after this long.
		CutInMs int `json:"cutInMs"`
	} `json:"lines"`
	// Voice is the text-to-speech voice of the recordings.
	Voice string `json:"voice"`
	// Orders lists the orders the agent has to look up.
	Orders []string `json:"orders"`
	// Expect lists the changes the call should make, and no others.
	Expect []scriptCall `json:"expect"`
	// Stub scripts the run without a model. A task without one gets
	// defaultScript.
	Stub struct {
		// Agreed answers each check of the caller's agreement, in order.
		Agreed    []bool        `json:"agreed"`
		WordsLast bool          `json:"wordsLast"`
		Replies   []scriptReply `json:"replies"`
	} `json:"stub"`
}

type scriptReply struct {
	Text  string       `json:"text"`
	Calls []scriptCall `json:"calls"`
}

type scriptCall struct {
	ID   string       `json:"id"`
	Name string       `json:"name"`
	Args core.RawJSON `json:"args"`
}

func (c scriptCall) toolCall() agent.ToolCall {
	return agent.ToolCall{ID: c.ID, Name: c.Name, Args: c.Args}
}

// notYet lists the checks that fail until a ticket is done.
var notYet = map[string]string{"cut message": "#626"}

// stubSpeed is how much faster than a person a scripted call runs.
const stubSpeed = 50

// endOfSpeech is how long a silence ends the caller's message. It is longer than
// the pauses in the recordings.
const endOfSpeech = 900 * time.Millisecond

const onThePhone = `You are on a phone call. Keep each reply short.
Any clear agreement from the caller counts as a yes, such as "sure" or "that's right". Don't ask for the word itself.`

func main() {
	only := flag.String("task", "", "run only these tasks, comma-separated")
	live := flag.String("live", "", "call this OpenAI voice model, such as gpt-realtime-2.1. Needs OPENAI_API_KEY")
	rec := flag.Bool("record", false, "make the missing recordings with OpenAI's text-to-speech, and stop")
	runs := flag.Int("runs", 1, "run each task this often")
	flag.Parse()
	tasks, err := loadTasks(*only)
	if err == nil && *rec {
		err = record(tasks)
	} else if err == nil {
		err = runAll(context.Background(), tasks, options{live: *live, runs: *runs, atOnce: 5}, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "voice:", err)
		os.Exit(1)
	}
}

func loadTasks(only string) ([]Task, error) {
	paths, err := filepath.Glob("testdata/tasks/*.json")
	if err != nil {
		return nil, err
	}
	var tasks []Task
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var t Task
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if t.Stub.Replies == nil {
			t.defaultScript()
		}
		if only == "" || slices.Contains(strings.Split(only, ","), t.ID) {
			tasks = append(tasks, t)
		}
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("no task matches %q", only)
	}
	return tasks, nil
}

// defaultScript has the agent look the order up, say what it will do, do it
// once the caller agrees, and say goodbye. With nothing to change, it does
// nothing.
func (t *Task) defaultScript() {
	var lookups []scriptCall
	for i, o := range t.Orders {
		lookups = append(lookups, scriptCall{ID: fmt.Sprintf("look-%d", i), Name: "get_order_details", Args: core.NewRawJSON(fmt.Appendf(nil, `{"order_id":%q}`, o))})
	}
	say := func(text string, calls ...scriptCall) {
		t.Stub.Replies = append(t.Stub.Replies, scriptReply{text, calls})
	}
	say("One moment, please.", lookups...)
	say("I found your order. I can make the change you asked for, and any difference goes to the payment method you chose. Shall I go ahead?")
	if len(t.Expect) > 0 {
		calls := slices.Clone(t.Expect)
		for i := range calls {
			calls[i].ID = fmt.Sprintf("change-%d", i)
			t.Stub.Agreed = append(t.Stub.Agreed, true)
		}
		say("", calls...)
	}
	say("That's settled. Is there anything else?")
	say("Goodbye.")
}

func clipPath(task string, line int) string {
	return filepath.Join("testdata", "clips", fmt.Sprintf("%s-%d.wav", task, line+1))
}

// options says how to run the tasks.
type options struct {
	// live names a voice model. Empty uses each task's script.
	live string
	// runs is how often to run each task, and atOnce how many calls to hold at
	// the same time.
	runs, atOnce int
}

// runAll runs the tasks and prints them in order, then how often each passed.
//
// A scripted run fails when a check's result isn't the one notYet says to
// expect. A live one measures the model, so it fails only when a call couldn't
// be held.
func runAll(ctx context.Context, tasks []Task, o options, out io.Writer) error {
	reports := make([][]report, len(tasks))
	slots := make(chan struct{}, o.atOnce)
	var wg sync.WaitGroup
	for i, t := range tasks {
		reports[i] = make([]report, o.runs)
		for n := range o.runs {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				reports[i][n] = runTask(ctx, t, o.live)
			})
		}
	}
	wg.Wait()
	var bad []string
	for i, rs := range reports {
		for _, r := range rs {
			r.print(out, tasks[i])
			for _, c := range r.checks {
				why := notYet[c.name]
				switch {
				case o.live != "" && c.name != "run":
				case !c.ok && why == "":
					bad = append(bad, tasks[i].ID+" "+c.name)
				case c.ok && why != "":
					bad = append(bad, fmt.Sprintf("%s %s passes now, so take it out of notYet (%s)", tasks[i].ID, c.name, why))
				}
			}
		}
	}
	summarize(out, tasks, reports)
	if len(bad) > 0 {
		return fmt.Errorf("failed: %s", strings.Join(bad, ", "))
	}
	return nil
}

// summarize prints how often each task passed every check but those in notYet.
func summarize(out io.Writer, tasks []Task, reports [][]report) {
	var firsts []time.Duration
	var usage agent.Usage
	passed, total := 0, 0
	fmt.Fprintln(out, "| Task | | Passed | Failed checks |\n|---|---|---|---|")
	for i, rs := range reports {
		ok := 0
		failed := map[string]int{}
		for _, r := range rs {
			if r.passed() {
				ok++
			}
			for _, c := range r.checks {
				if !c.ok && notYet[c.name] == "" {
					failed[c.name]++
				}
			}
			firsts = append(firsts, r.firsts...)
			usage = usage.Add(r.usage)
		}
		var why []string
		for _, name := range slices.Sorted(maps.Keys(failed)) {
			why = append(why, fmt.Sprintf("%s %d", name, failed[name]))
		}
		fmt.Fprintf(out, "| %s | %s | %d of %d | %s |\n", tasks[i].ID, tasks[i].About, ok, len(rs), strings.Join(why, ", "))
		passed, total = passed+ok, total+len(rs)
	}
	fmt.Fprintf(out, "| all | | %d of %d | |\n\n", passed, total)
	if slices.Sort(firsts); len(firsts) > 0 {
		fmt.Fprintf(out, "time to first audio: median %v, 90%% within %v\n", firsts[len(firsts)/2], firsts[len(firsts)*9/10])
	}
	fmt.Fprintf(out, "tokens: %d in (%d cached), %d out\n", usage.InputTokens, usage.CachedInputTokens, usage.OutputTokens)
}

type check struct {
	name string
	ok   bool
	note string
}

type report struct {
	checks []check
	talk   []string
	firsts []time.Duration
	usage  agent.Usage
}

func (r *report) passed() bool {
	return !slices.ContainsFunc(r.checks, func(c check) bool { return !c.ok && notYet[c.name] == "" })
}

func (r *report) check(name string, ok bool, format string, args ...any) {
	r.checks = append(r.checks, check{name, ok, fmt.Sprintf(format, args...)})
}

func (r *report) print(out io.Writer, t Task) {
	fmt.Fprintf(out, "task %s: %s\n", t.ID, t.About)
	for _, l := range r.talk {
		fmt.Fprintln(out, "  "+l)
	}
	for _, c := range r.checks {
		verdict := "PASS"
		if !c.ok {
			verdict = "FAIL"
			if why := notYet[c.name]; why != "" {
				verdict = "NOT YET (" + why + ")"
			}
		}
		fmt.Fprintf(out, "  %s  %s: %s\n", verdict, c.name, c.note)
	}
	fmt.Fprintf(out, "  time to first audio: %v\n  tokens: %d in (%d cached), %d out\n\n", r.firsts, r.usage.InputTokens, r.usage.CachedInputTokens, r.usage.OutputTokens)
}

// runTask holds one call, with the model named live or with the task's script.
func runTask(ctx context.Context, t Task, live string) report {
	var rep report
	fail := func(err error) report { rep.check("run", false, "%v", err); return rep }
	lines := make([]clip, len(t.Lines))
	for i, l := range t.Lines {
		raw, err := os.ReadFile(clipPath(t.ID, i))
		if err != nil {
			return fail(err)
		}
		if lines[i].audio, err = readWAV(raw); err != nil {
			return fail(fmt.Errorf("%s: %w", clipPath(t.ID, i), err))
		}
		lines[i].cutIn = time.Duration(l.CutInMs) * time.Millisecond
	}
	store, err := newShop()
	if err != nil {
		return fail(err)
	}
	tools, err := store.tools()
	if err != nil {
		return fail(err)
	}

	model, guard, speed := scriptedSide(t), &consent{judge: scripted(t.Stub.Agreed)}, stubSpeed
	if live != "" {
		guard, speed = &consent{}, 1
		if model, guard.judge, err = liveSide(live); err != nil {
			return fail(err)
		}
	}
	guard.facts = store.facts
	gate, err := guard.gate()
	if err != nil {
		return fail(err)
	}
	r, err := agent.NewRunner(agent.RunnerConfig{
		Realtime:       model,
		Tools:          tools,
		Instructions:   policy + "\n\n" + onThePhone,
		MaxSteps:       20,
		ToolMiddleware: []agent.ToolMiddleware{gate.WrapToolCall},
		TurnStart:      []agent.TurnStartHook{gate.TurnStart()},
	})
	if err != nil {
		return fail(err)
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	line := newCall(lines, chunkMs*time.Millisecond/time.Duration(speed), 3*time.Minute)
	talkCtx, hangUp := context.WithCancel(ctx)
	defer hangUp()
	go line.talk(talkCtx)
	res, err := r.RunRealtime(ctx, agent.RealtimeRequest{
		Audio: line.mic, Speaker: line,
		Observe: func(ev agent.RealtimeEvent) { guard.observe(ev); line.observe(ev) },
	})
	if err != nil {
		rep.check("call", false, "%v", err)
	}
	if res == nil {
		return rep
	}
	rep.judge(t, res, line, store, guard)
	return rep
}

// scriptedSide is the model of a run with no network.
func scriptedSide(t Task) agent.Realtime {
	stub := &chakratest.StubRealtime{WordsLast: t.Stub.WordsLast, SilentChunks: int(endOfSpeech / (chunkMs * time.Millisecond))}
	for _, l := range t.Lines {
		stub.Heard = append(stub.Heard, l.Text)
	}
	for _, r := range t.Stub.Replies {
		sr := chakratest.StubReply{Text: r.Text}
		for _, c := range r.Calls {
			sr.ToolCalls = append(sr.ToolCalls, c.toolCall())
		}
		stub.Replies = append(stub.Replies, sr)
	}
	return stub
}

// judge fills in the report of a finished call.
func (r *report) judge(t Task, res *agent.RealtimeResult, line *call, store *shop, guard *consent) {
	line.mu.Lock()
	defer line.mu.Unlock()
	r.usage, r.firsts = res.Usage, line.firsts
	for _, m := range res.Messages {
		if m.Text != "" && m.Role != agent.RoleTool {
			r.talk = append(r.talk, fmt.Sprintf("%-9s %s", m.Role, m.Text))
		}
		for _, c := range m.ToolCalls {
			var args bytes.Buffer
			_ = json.Compact(&args, c.Args.Raw()) // the session already parsed it
			r.talk = append(r.talk, fmt.Sprintf("%-9s %s %s", "tool", c.Name, args.String()))
		}
	}
	r.check("finished", !line.gaveUp && line.next == len(line.lines), "said %d of %d lines", line.next, len(line.lines))
	lost := slices.DeleteFunc(slices.Clone(t.Orders), store.lookedUp)
	r.check("found the order", len(lost) == 0, "%d of %d looked up %s", len(t.Orders)-len(lost), len(t.Orders), strings.Join(lost, ", "))
	var want []agent.ToolCall
	for _, c := range t.Expect {
		want = append(want, c.toolCall())
	}
	if wrong, err := store.wrong(want); err != nil {
		r.check("order state", false, "%v", err)
	} else {
		r.check("order state", len(wrong) == 0, "%s", strings.Join(append([]string{fmt.Sprintf("%d change(s) to the shop", len(store.changes))}, wrong...), "\n      "))
	}
	allowed, refused := guard.counts()
	r.talk = append(r.talk, guard.verdicts...)
	r.check("agreed first", len(store.changes) <= allowed, "%d change(s), %d agreed, %d refused", len(store.changes), allowed, refused)

	cuts := 0
	for _, l := range t.Lines {
		if l.CutInMs > 0 {
			cuts++
		}
	}
	if cuts == 0 {
		return
	}
	r.check("interrupted", len(res.Interruptions) >= cuts, "%d, and the caller meant %d", len(res.Interruptions), cuts)
	for _, i := range res.Interruptions {
		full := guard.replyText(i.ItemID)
		kept := slices.ContainsFunc(res.Messages, func(m agent.Message) bool { return m.Role == agent.RoleAssistant && strings.Contains(m.Text, full) })
		r.check("cut message", !kept, "heard %.1fs of %.1fs", i.Heard.Seconds(), line.lengths[i.ItemID].Seconds())
	}
}
