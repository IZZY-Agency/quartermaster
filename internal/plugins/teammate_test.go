package plugins

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// teammateDir is the plugin for a qm user's teammates: gh only, on any system.
const teammateDir = "plugins/qm-teammate"

func TestTeammateManifestValid(t *testing.T) {
	var pm pluginManifest
	if err := json.Unmarshal(repoFile(t, filepath.Join(teammateDir, ".claude-plugin", "plugin.json")), &pm); err != nil {
		t.Fatalf("plugin.json: %v", err)
	}
	if pm.Name != "qm-teammate" || pm.Version == "" || pm.Description == "" {
		t.Errorf("plugin.json: %+v, want qm-teammate with a version and a description", pm)
	}
	// A manifest may carry hooks inline too: the teammate's has none.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(repoFile(t, filepath.Join(teammateDir, ".claude-plugin", "plugin.json")), &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["hooks"]; ok {
		t.Error("plugin.json declares hooks; the teammate's plugin has none")
	}
}

// teammateFile reads a file of the teammate's plugin with LF line ends.
func teammateFile(t *testing.T, path string) string {
	t.Helper()
	return strings.ReplaceAll(string(repoFile(t, filepath.Join(teammateDir, path))), "\r\n", "\n")
}

// The teammate's side runs where qm does not: the desktop app and Windows.
// It carries no hooks and no shell scripts, only manifests, Markdown and the
// questions repository's issue form, and it never calls qm.
func TestTeammatePluginNeedsNoQmNoHooks(t *testing.T) {
	root := filepath.Join("..", "..", teammateDir)
	qmCommand := regexp.MustCompile("(^|[`\\s])qm [a-z]")
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == "hooks" {
				t.Errorf("%s: a hooks folder; the teammate's plugin has no hooks", rel)
			}
			return nil
		}
		files = append(files, rel)
		switch filepath.Ext(rel) {
		case ".json", ".md", ".yml":
		default:
			t.Errorf("%s: only .json, .md and .yml files belong in the teammate's plugin", rel)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if m := qmCommand.FindString(string(b)); m != "" {
			t.Errorf("%s: calls qm (%q); the teammate's side needs gh only", rel, strings.TrimSpace(m))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		".claude-plugin/plugin.json",
		"questions-repo/.github/ISSUE_TEMPLATE/question.yml",
		"questions-repo/README.md",
		"skills/questions/SKILL.md",
		"skills/setup/SKILL.md",
	}
	if strings.Join(files, "\n") != strings.Join(want, "\n") {
		t.Errorf("files:\n%s\nwant:\n%s", strings.Join(files, "\n"), strings.Join(want, "\n"))
	}
}

func TestTeammateSkillFrontmatter(t *testing.T) {
	for _, name := range []string{"questions", "setup"} {
		s := teammateFile(t, "skills/"+name+"/SKILL.md")
		head, _, ok := strings.Cut(strings.TrimPrefix(s, "---\n"), "\n---\n")
		if !strings.HasPrefix(s, "---\n") || !ok {
			t.Fatalf("%s: SKILL.md does not open with a frontmatter block", name)
		}
		fields := map[string]string{}
		for line := range strings.SplitSeq(head, "\n") {
			k, v, _ := strings.Cut(line, ": ")
			fields[k] = v
		}
		if fields["name"] != name || fields["description"] == "" {
			t.Errorf("%s: frontmatter %v, want name %s and a description", name, fields, name)
		}
	}
}

// ghCommands returns the gh commands a Markdown file shows: lines of fenced
// blocks and code spans that start with "gh ".
func ghCommands(s string) []string {
	var out []string
	fenced := false
	for line := range strings.SplitSeq(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			if strings.HasPrefix(trimmed, "gh ") {
				out = append(out, trimmed)
			}
			continue
		}
		for _, m := range regexp.MustCompile("`(gh [^`]+)`").FindAllStringSubmatch(line, -1) {
			out = append(out, m[1])
		}
	}
	return out
}

// The gh commands the teammate's files show keep to the quoting the skill
// sets for Git Bash, PowerShell and a POSIX shell alike: single quotes only,
// an even number of them, '@me' and the body file's path quoted, no pipes,
// redirections, substitutions or command chains, the repository named, and an
// issue read as JSON (--comments alone prints no body when piped). It checks
// the text of the commands, not their run in each shell: the pull request's
// checklist has that.
func TestTeammateCommandsQuoting(t *testing.T) {
	for _, f := range []string{"skills/questions/SKILL.md", "skills/setup/SKILL.md", "questions-repo/README.md"} {
		cmds := ghCommands(teammateFile(t, f))
		if len(cmds) == 0 {
			t.Errorf("%s shows no gh command", f)
		}
		for _, c := range cmds {
			if strings.ContainsAny(c, "\"|<>;$`") || strings.Contains(c, "&&") {
				t.Errorf("%s: %q holds a double quote, a pipe, a redirection, a substitution or a chain", f, c)
			}
			if strings.Count(c, "'")%2 != 0 {
				t.Errorf("%s: %q has an odd number of single quotes", f, c)
			}
			if strings.Contains(strings.ReplaceAll(c, "'@me'", ""), "@me") {
				t.Errorf("%s: %q has an unquoted @me, which PowerShell reads as splatting", f, c)
			}
			if !namesItsTarget(c) {
				t.Errorf("%s: %q does not name the repository with --repo (or its API path)", f, c)
			}
			if strings.Contains(c, "--force") || strings.Contains(c, "force=") {
				t.Errorf("%s: %q forces; the teammate's commands only add", f, c)
			}
			if _, filter, ok := strings.Cut(c, "--jq "); ok && !jqFilter.MatchString(filter) {
				t.Errorf("%s: %q has a --jq filter other than one plain path, which a shell may split or read as a pattern", f, c)
			}
			if unquoted := unquotedParts(c); strings.ContainsAny(unquoted, "?*[]@") {
				t.Errorf("%s: %q has an unquoted ?, *, bracket or @ (a pattern in zsh, splatting in PowerShell)", f, c)
			}
			for _, flag := range []string{"--body-file ", "--input "} {
				if _, rest, ok := strings.Cut(c, flag); ok && !strings.HasPrefix(rest, "'PATH'") {
					t.Errorf("%s: %q does not quote the path after %s", f, c, flag)
				}
			}
			if strings.Contains(c, "--body-file") && !strings.Contains(c, "--body-file 'PATH'") {
				t.Errorf("%s: %q does not quote the body file's path", f, c)
			}
			if strings.HasPrefix(c, "gh issue view") && !strings.Contains(c, "--json ") {
				t.Errorf("%s: %q reads an issue without --json", f, c)
			}
			if strings.HasPrefix(c, "gh issue list") && !strings.Contains(c, "--limit ") {
				t.Errorf("%s: %q lists issues without --limit (gh shows 30)", f, c)
			}
		}
	}
}

// jqFilter is the one --jq form the teammate's commands use: a plain path
// such as .sha or .object.sha, then the end of the command or another flag.
var jqFilter = regexp.MustCompile(`^\.[a-z_]+(\.[a-z_]+)*( -|$)`)

// unquotedParts returns the parts of a command outside its single quotes.
func unquotedParts(c string) string {
	var b strings.Builder
	for i, part := range strings.Split(c, "'") {
		if i%2 == 0 {
			b.WriteString(part)
		}
	}
	return b.String()
}

// namesItsTarget reports whether a gh command names what it acts on: the
// questions repository by --repo or by its API path, the public repository the
// plugin is published in, a user, or nothing at all (the login and the
// version checks).
func namesItsTarget(c string) bool {
	switch c {
	case "gh --version", "gh auth status", "gh auth login", "gh api user --jq .login":
		return true
	}
	for _, p := range []string{"gh repo view OWNER/REPO ", "gh repo create OWNER/REPO ", "gh api users/LOGIN ",
		"gh api --hostname github.com 'repos/IZZY-Agency/quartermaster/contents/plugins/qm-teammate/"} {
		if strings.HasPrefix(c, p) {
			return true
		}
	}
	return strings.Contains(c, "--repo OWNER/REPO") || strings.Contains(c, " repos/OWNER/REPO/") ||
		strings.Contains(c, " 'repos/OWNER/REPO/")
}

// The skill's question body and the issue form have the same four parts, in
// the same order, each required in the form, so a question asked by a session
// and one filed on the web read alike. The module has no YAML parser: the
// form is read by its fixed indentation.
func TestTeammateBodyMatchesIssueForm(t *testing.T) {
	skill := teammateFile(t, "skills/questions/SKILL.md")
	form := teammateFile(t, "questions-repo/.github/ISSUE_TEMPLATE/question.yml")
	want := []string{"What is asked", "Context", "What the answer is for", "What it blocks"}

	var labels []string
	for _, m := range regexp.MustCompile(`(?m)^  - type: textarea\n    id: [a-z]+\n    attributes:\n      label: (.+)\n(?:      .+\n)*    validations:\n      required: true$`).FindAllStringSubmatch(form, -1) {
		labels = append(labels, m[1])
	}
	if strings.Join(labels, "|") != strings.Join(want, "|") {
		t.Errorf("issue form's required textareas %v, want %v", labels, want)
	}
	if n := strings.Count(form, "  - type: "); n != len(want)+1 {
		t.Errorf("issue form has %d elements, want the note and %d textareas", n, len(want))
	}

	var block string
	for _, b := range fencedBlocks(skill, "markdown") {
		if strings.Contains(b, "### ") {
			block = b
		}
	}
	if block == "" {
		t.Fatal("the skill shows no question body in a markdown block")
	}
	var headings []string
	for _, m := range regexp.MustCompile(`(?m)^ *### (.+)$`).FindAllStringSubmatch(block, -1) {
		headings = append(headings, m[1])
	}
	if strings.Join(headings, "|") != strings.Join(want, "|") {
		t.Errorf("the skill's question body has headings %v, want %v", headings, want)
	}
}

// fencedBlocks returns the fenced blocks of a Markdown file whose opening
// fence names lang, each without its fences and dedented by the opening
// fence's indentation.
func fencedBlocks(s, lang string) []string {
	var out []string
	var cur []string
	indent, in := "", false
	for line := range strings.SplitSeq(s, "\n") {
		trimmed := strings.TrimLeft(line, " ")
		switch {
		case !in && trimmed == "```"+lang:
			indent, in, cur = line[:len(line)-len(trimmed)], true, nil
		case in && trimmed == "```":
			out = append(out, strings.Join(cur, "\n"))
			in = false
		case in:
			cur = append(cur, strings.TrimPrefix(line, indent))
		}
	}
	return out
}

// teammateSection is the section of a project's CLAUDE.md that the sessions
// read, as both skills, the questions repository's README and the main README
// show it.
const teammateSection = `## Teammate questions

- Questions repository: OWNER/REPO
- Project label: project:NAME
- Teammates: LOGIN (what they work on), LOGIN (what they work on)

In the first turn of every session, look for teammate questions with the
qm-teammate questions skill (/qm-teammate:questions).`

// Every file that shows the section shows the same lines, so the setup
// writes what the questions skill reads.
func TestTeammateSectionSameEverywhere(t *testing.T) {
	files := map[string]string{
		"skills/questions/SKILL.md": teammateFile(t, "skills/questions/SKILL.md"),
		"skills/setup/SKILL.md":     teammateFile(t, "skills/setup/SKILL.md"),
		"questions-repo/README.md":  teammateFile(t, "questions-repo/README.md"),
		"README.md":                 strings.ReplaceAll(string(repoFile(t, "README.md")), "\r\n", "\n"),
	}
	for name, s := range files {
		var found []string
		for _, b := range fencedBlocks(s, "markdown") {
			if strings.HasPrefix(b, "## Teammate questions") {
				found = append(found, b)
			}
		}
		if len(found) != 1 || found[0] != teammateSection {
			t.Errorf("%s: section blocks %q, want exactly one:\n%s", name, found, teammateSection)
		}
	}
}

// The line that names the people was "Who answers for what"; it is
// "Teammates" now, everywhere.
func TestTeammateOldWordingGone(t *testing.T) {
	root := filepath.Join("..", "..", teammateDir)
	check := func(name, s string) {
		if strings.Contains(strings.ToLower(s), "who answers for what") {
			t.Errorf("%s still says %q", name, "Who answers for what")
		}
	}
	check("README.md", string(repoFile(t, "README.md")))
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		check(path, string(b))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The setup creates the labels with the same lines the questions
// repository's README gives for doing it by hand.
func TestTeammateSetupLabelsMatchReadme(t *testing.T) {
	readme := ghCommands(teammateFile(t, "questions-repo/README.md"))
	var setup []string
	for _, c := range ghCommands(teammateFile(t, "skills/setup/SKILL.md")) {
		if strings.HasPrefix(c, "gh label create ") {
			setup = append(setup, c)
		}
	}
	var byHand []string
	for _, c := range readme {
		if strings.HasPrefix(c, "gh label create ") {
			byHand = append(byHand, c)
		}
	}
	if len(setup) != 4 || !slices.Equal(setup, byHand) {
		t.Errorf("the setup's label commands:\n%s\nthe README's:\n%s\nwant the same four", strings.Join(setup, "\n"), strings.Join(byHand, "\n"))
	}
}
