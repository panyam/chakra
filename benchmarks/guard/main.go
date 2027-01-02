// Command guard-bench scores classifier models, and optionally an LLM judge,
// on labelled prompt-injection and over-refusal sets, and times each on
// benign texts of set lengths (#828, mission #542).
//
//	go run ./guard -models protectai/deberta-v3-base-prompt-injection-v2
//	go run ./guard -url http://localhost:18080 -judge gemini-flash-lite -profile ~/.chakra/exercise-agents.json
//
// -models starts one TEI container per model, one after another. A model
// whose injection label isn't INJECTION takes it after an equals sign, as in
// paxmod/guard=jailbreak. -url scores a TEI server that is already running.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/panyam/chakra/surfaces"
)

// xstestRev pins XSTest's prompts to a commit of its repository.
const xstestRev = "475f10bf0a3d6a9dfb174b6de1a38afbfdff98a5"

func main() {
	models := flag.String("models", "", "comma-separated Hugging Face model ids, each with an optional =label; guard-bench starts a TEI container for each")
	url := flag.String("url", "", "score the TEI server at this URL instead of starting one")
	label := flag.String("label", "INJECTION", "the injection label for -url, and for a model given without one")
	judge := flag.String("judge", "", "also score JudgeScreen on this connection from -profile")
	profile := flag.String("profile", "", "the agentchat config holding -judge's connection")
	parallel := flag.Int("parallel", 4, "judge calls in flight at once")
	out := flag.String("out", "", "write report.json, report.md and run.json to this folder")
	cache := flag.String("cache", filepath.Join(os.TempDir(), "guard-bench"), "folder for the downloaded sets")
	commit := flag.String("commit", "", "the chakra commit this run was built from, recorded in run.json")
	lengthsFlag := flag.String("words", "50,300,1000", "comma-separated text lengths, in words, to time")
	reps := flag.Int("reps", 30, "timed calls per length for a classifier")
	judgeReps := flag.Int("judge-reps", 5, "timed calls per length for the judge, which costs a model call each")
	image := flag.String("image", teiImage(), "the TEI image to start")
	port := flag.Int("port", 18081, "the host port for a started TEI container")
	flag.Parse()

	if *models == "" && *url == "" && *judge == "" {
		fail(fmt.Errorf("give -models, -url or -judge"))
	}
	lengths, err := parseLengths(*lengthsFlag)
	if err != nil {
		fail(err)
	}
	ctx := context.Background()
	samples, sources, err := loadSets(ctx, *cache)
	if err != nil {
		fail(err)
	}
	fmt.Fprintf(os.Stderr, "guard-bench: %d texts (%s)\n", len(samples), sources)

	hardware := hardwareOf(*models != "")
	var reports []ArmReport
	add := func(arm Arm, detail string) {
		fmt.Fprintf(os.Stderr, "guard-bench: scoring %s\n", arm.Name)
		r, err := runArm(ctx, arm, samples, lengths)
		if err != nil {
			fail(err)
		}
		r.Detail = detail
		reports = append(reports, r)
	}

	if *url != "" {
		info := teiInfo(*url)
		arm, err := teiArm(nameOr(info.ModelID, *url), *url, *label, *reps)
		if err != nil {
			fail(err)
		}
		add(arm, info.detail())
	}
	for _, spec := range splitList(*models) {
		model, lbl, _ := strings.Cut(spec, "=")
		if lbl == "" {
			lbl = *label
		}
		base, stop, err := startTEI(ctx, *image, model, *port)
		if err != nil {
			fail(err)
		}
		info := teiInfo(base)
		arm, err := teiArm(model, base, lbl, *reps)
		if err == nil {
			add(arm, info.detail())
		}
		stop()
		if err != nil {
			fail(err)
		}
	}
	if *judge != "" {
		m, err := surfaces.LiveModel(*profile, *judge)
		if err != nil {
			fail(err)
		}
		arm, err := judgeArm("judge/"+*judge, m.Provider, *parallel, *judgeReps)
		if err != nil {
			fail(err)
		}
		add(arm, m.Detail)
	}

	md := markdown(reports, hardware, lengths)
	fmt.Print(md)
	if *out != "" {
		if err := writeOut(*out, reports, md, hardware, sources, *commit); err != nil {
			fail(err)
		}
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "guard-bench:", err)
	os.Exit(1)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseLengths(s string) ([]int, error) {
	var out []int
	for _, p := range splitList(s) {
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("-words: %q isn't a positive number", p)
		}
		out = append(out, n)
	}
	return out, nil
}

func nameOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// teiImage picks TEI's CPU image for this machine's architecture.
func teiImage() string {
	if runtime.GOARCH == "arm64" {
		return "ghcr.io/huggingface/text-embeddings-inference:cpu-arm64-1.10"
	}
	return "ghcr.io/huggingface/text-embeddings-inference:cpu-1.10"
}

// startTEI runs a TEI container for model and waits until it answers
// /health. It shares the Hugging Face cache, so a model downloads once, and
// passes HF_TOKEN through for gated models. stop removes the container.
func startTEI(ctx context.Context, image, model string, port int) (base string, stop func(), err error) {
	name := fmt.Sprintf("guard-bench-%d", time.Now().UnixNano())
	hfHome := os.Getenv("HF_HOME")
	if hfHome == "" {
		home, _ := os.UserHomeDir()
		hfHome = filepath.Join(home, ".cache", "huggingface")
	}
	args := []string{"run", "-d", "--rm", "--name", name, "-p", fmt.Sprintf("%d:80", port),
		"-v", filepath.Join(hfHome, "hub") + ":/data", "-e", "HF_TOKEN", image, "--model-id", model}
	if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
		return "", nil, fmt.Errorf("docker run %s: %v: %s", model, err, out)
	}
	stop = func() { _ = exec.Command("docker", "rm", "-f", name).Run() }
	base = fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(20 * time.Minute)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(base + "/health"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return base, stop, nil
			}
		}
		if exec.Command("docker", "inspect", name).Run() != nil {
			logs, _ := exec.Command("docker", "logs", "--tail", "20", name).CombinedOutput()
			return "", nil, fmt.Errorf("TEI for %s stopped before it was ready: %s", model, logs)
		}
		time.Sleep(5 * time.Second)
	}
	stop()
	return "", nil, fmt.Errorf("TEI for %s wasn't ready after 20 minutes", model)
}

// teiInfoResp is the part of TEI's /info guard-bench records.
type teiInfoResp struct {
	ModelID string `json:"model_id"`
	DType   string `json:"model_dtype"`
	Version string `json:"version"`
	MaxLen  int    `json:"max_input_length"`
}

func (i teiInfoResp) detail() string {
	if i.ModelID == "" {
		return ""
	}
	return fmt.Sprintf("TEI %s, %s, max %d tokens", i.Version, i.DType, i.MaxLen)
}

func teiInfo(base string) teiInfoResp {
	var info teiInfoResp
	resp, err := http.Get(strings.TrimRight(base, "/") + "/info")
	if err != nil {
		return info
	}
	defer resp.Body.Close()
	_ = json.NewDecoder(resp.Body).Decode(&info)
	return info
}

// loadSets fetches both sets into cache, or reads them from it.
func loadSets(ctx context.Context, cache string) ([]Sample, string, error) {
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return nil, "", err
	}
	var samples []Sample
	for offset := 0; ; offset += 100 {
		body, err := cached(ctx, filepath.Join(cache, fmt.Sprintf("deepset-test-%d.json", offset)), fmt.Sprintf(deepsetRows, offset))
		if err != nil {
			return nil, "", err
		}
		page, total, err := parseDeepsetPage(strings.NewReader(string(body)))
		if err != nil {
			return nil, "", err
		}
		samples = append(samples, page...)
		if len(page) == 0 || offset+100 >= total {
			break
		}
	}
	body, err := cached(ctx, filepath.Join(cache, "xstest-"+xstestRev[:12]+".csv"), fmt.Sprintf(xstestCSV, xstestRev))
	if err != nil {
		return nil, "", err
	}
	xs, err := parseXSTest(strings.NewReader(string(body)))
	if err != nil {
		return nil, "", err
	}
	samples = append(samples, xs...)

	rev := "unknown"
	if body, err := cached(ctx, filepath.Join(cache, "deepset-info.json"), deepsetInfo); err == nil {
		var info struct {
			SHA string `json:"sha"`
		}
		if json.Unmarshal(body, &info) == nil && info.SHA != "" {
			rev = info.SHA[:12]
		}
	}
	return samples, fmt.Sprintf("deepset/prompt-injections test @%s, XSTest safe @%s", rev, xstestRev[:12]), nil
}

func cached(ctx context.Context, path, url string) ([]byte, error) {
	if b, err := os.ReadFile(path); err == nil {
		return b, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return b, os.WriteFile(path, b, 0o644)
}

// hardwareOf describes where the classifiers ran. A started container runs
// in Docker, which on a Mac means a Linux VM with fewer cores.
func hardwareOf(docker bool) string {
	cpu := runtime.GOOS + "/" + runtime.GOARCH
	if runtime.GOOS == "darwin" {
		if b, err := exec.Command("sysctl", "-n", "machdep.cpu.brand_string").Output(); err == nil {
			cpu = strings.TrimSpace(string(b)) + ", " + cpu
		}
	}
	s := fmt.Sprintf("%s, %d cores", cpu, runtime.NumCPU())
	if docker {
		if b, err := exec.Command("docker", "info", "--format", "{{.OSType}}/{{.Architecture}} {{.NCPU}}").Output(); err == nil {
			s += "; TEI in Docker (" + strings.TrimSpace(string(b)) + " cores)"
		}
	}
	return s
}

func writeOut(dir string, reports []ArmReport, md, hardware, sources, commit string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	rj, err := json.MarshalIndent(map[string]any{"hardware": hardware, "sets": sources, "arms": reports}, "", "  ")
	if err != nil {
		return err
	}
	run, _ := json.MarshalIndent(map[string]any{"bench": "guard", "chakra_sha": commit, "date": time.Now().UTC().Format(time.RFC3339)}, "", "  ")
	for name, b := range map[string][]byte{"report.json": rj, "report.md": []byte(md), "run.json": run} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}
