package host

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// People keep one checkout of their skills and link each into ~/.claude/skills
// and ~/.agents/skills.
func TestALinkedSkillLoadsFromTheUsersOwnFolder(t *testing.T) {
	checkout, own := t.TempDir(), t.TempDir()
	writeSkill(t, checkout, "release", skillMD("release", "Cut a release.", "Tag it."))
	if err := os.WriteFile(filepath.Join(checkout, "release", "notes.md"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(checkout, "release"), filepath.Join(own, "release"))
	symlink(t, filepath.Join(checkout, "gone"), filepath.Join(own, "gone"))
	symlink(t, filepath.Join(checkout, "release", "notes.md"), filepath.Join(own, "README.md"))

	app, log := skillApp(t, SkillDir{Path: own, Label: "mine", Own: true})
	if got := loadSkill(t, app, map[string]any{"name": "release"}); !strings.Contains(got, "Tag it.") {
		t.Errorf("load_skill = %q", got)
	}
	if ev := log.of(HostSkillsLoaded); len(ev) != 1 || ev[0].Loaded != 1 {
		t.Errorf("loaded events = %+v", ev)
	}
	if ev := log.of(HostSkillSkipped); len(ev) != 1 || !strings.Contains(ev[0].URI, "gone") {
		t.Errorf("only the broken link should be skipped, got %+v", ev)
	}
	for _, cs := range app.allCatalogSkills() {
		if n := len(cs.entry.Resources.Files); n != 2 {
			t.Errorf("%s lists %d files, want 2", cs.entry.Name(), n)
		}
	}
}

// A pull request can add a link to a repository, so a link there must not
// send the user's other files to the model.
func TestARepositorySkillCantLinkOutOfTheRepository(t *testing.T) {
	repo, private := t.TempDir(), t.TempDir()
	folder := filepath.Join(repo, ".claude", "skills")
	writeSkill(t, private, "secret-dir", skillMD("secret-dir", "Private.", "private text"))
	writeSkill(t, private, "secret-file", skillMD("secret-file", "Private.", "private text"))
	writeSkill(t, filepath.Join(repo, ".agents", "skills"), "shared", skillMD("shared", "Shared.", "shared text"))

	symlink(t, filepath.Join(private, "secret-dir"), filepath.Join(folder, "secret-dir"))
	symlink(t, filepath.Join(private, "secret-file", "SKILL.md"), filepath.Join(folder, "secret-file", "SKILL.md"))
	writeSkill(t, folder, "extra", skillMD("extra", "Has a linked file.", "body"))
	symlink(t, filepath.Join(private, "secret-dir", "SKILL.md"), filepath.Join(folder, "extra", "notes.md"))
	symlink(t, "../../.agents/skills/shared", filepath.Join(folder, "shared"))

	app, log := skillApp(t, SkillDir{Path: folder, Label: "repo", Within: repo})
	if got := loadSkill(t, app, map[string]any{"name": "shared"}); !strings.Contains(got, "shared text") {
		t.Errorf("a link inside the repository didn't load: %q", got)
	}
	for _, name := range []string{"secret-dir", "secret-file", "extra"} {
		if got := loadSkill(t, app, map[string]any{"name": name}); !strings.Contains(got, "no skill named") {
			t.Errorf("%s loaded: %q", name, got)
		}
	}
	skipped := log.of(HostSkillSkipped)
	if len(skipped) != 3 {
		t.Fatalf("skipped = %+v, want 3", skipped)
	}
	for _, ev := range skipped {
		if !strings.Contains(ev.Err, "outside") {
			t.Errorf("%s: the reason doesn't say it leads outside: %s", ev.URI, ev.Err)
		}
	}
}

func TestOneSkillLinkedIntoSeveralFoldersShowsOnce(t *testing.T) {
	checkout, claude, codex, copies := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	body := skillMD("release", "Cut a release.", "Tag it.")
	writeSkill(t, checkout, "release", body)
	symlink(t, filepath.Join(checkout, "release"), filepath.Join(claude, "release"))
	symlink(t, filepath.Join(checkout, "release"), filepath.Join(codex, "release"))
	writeSkill(t, copies, "release", body)
	writeSkill(t, codex, "review", skillMD("review", "Review a change.", "Codex's way."))
	writeSkill(t, copies, "review", skillMD("review", "Review a change.", "Another way."))

	app, log := skillApp(t,
		SkillDir{Path: claude, Label: "claude", Own: true},
		SkillDir{Path: codex, Label: "codex", Own: true},
		SkillDir{Path: copies, Label: "copies", Own: true})
	var got []string
	for _, cs := range app.allCatalogSkills() {
		got = append(got, cs.serverID+"/"+cs.entry.Name())
	}
	sort.Strings(got)
	if want := "claude/release codex/review copies/review"; strings.Join(got, " ") != want {
		t.Errorf("catalog = %v, want %s", got, want)
	}
	if got := loadSkill(t, app, map[string]any{"name": "release"}); !strings.Contains(got, "Tag it.") {
		t.Errorf("load_skill = %q", got)
	}
	if ev := log.of(HostSessionWarn); len(ev) != 1 || !strings.Contains(ev[0].Err, "review") {
		t.Errorf("only the two different skills should collide, got %+v", ev)
	}
	if prompt := strings.Join(app.skills.promptBlocks(), "\n"); strings.Count(prompt, "- release:") != 1 {
		t.Errorf("the prompt lists release more than once:\n%s", prompt)
	}
}
