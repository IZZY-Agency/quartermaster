package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("TYPESAFE_API_KEY", "")
	return dir
}

func TestConfigDefaults(t *testing.T) {
	isolate(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.ReadBudget != 8 || c.WorkerWindow["sonnet"] != 250000 || c.WorkerWindow["opus"] != 400000 || c.WorkerWindow["fable"] != 400000 {
		t.Errorf("budget %d window %v", c.ReadBudget, c.WorkerWindow)
	}
	if c.Launcher != "auto" || c.Privacy.LocalModel != "auto" {
		t.Errorf("launcher %q local model %q", c.Launcher, c.Privacy.LocalModel)
	}
	if len(c.Worker.Plugins) != 0 || len(c.Privacy.Clients) != 0 || len(c.Notify) != 0 {
		t.Errorf("want empty lists: %+v", c)
	}
	if c.Rule("any-rule") != "on" {
		t.Errorf("rule default %q, want on", c.Rule("any-rule"))
	}
}

func TestConfigXDG(t *testing.T) {
	dir := isolate(t)
	want := filepath.Join(dir, "quartermaster", "config.json")
	if got, err := Path(); err != nil || got != want {
		t.Fatalf("Path() = %q, %v; want %q", got, err, want)
	}
	c, _ := Load()
	if err := Save(c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("saved file not under XDG_CONFIG_HOME: %v", err)
	}
}

func TestConfigSaveMode(t *testing.T) {
	dir := isolate(t)
	c, _ := Load()
	if err := Save(c); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "quartermaster", "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode %v, want 0600", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Join(dir, "quartermaster"))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("folder mode %v, want 0700", di.Mode().Perm())
	}
}

func TestConfigRoundTrip(t *testing.T) {
	isolate(t)
	c, _ := Load()
	c.Privacy.Clients = []Pseudonym{{Pattern: "Acme", Replace: "client-a"}}
	c.Worker.Plugins = []string{"example-plugin"}
	c.Rules = map[string]string{"read-budget": "note"}
	c.WorkerWindow["sonnet"] = 200000
	c.TypeSafeKey = "file-key"
	if err := Save(c); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Privacy.Clients) != 1 || got.Privacy.Clients[0].Replace != "client-a" || got.Worker.Plugins[0] != "example-plugin" {
		t.Errorf("lists lost: %+v", got)
	}
	if got.Rule("read-budget") != "note" || got.Rule("other") != "on" {
		t.Errorf("rules %v", got.Rules)
	}
	if got.WorkerWindow["sonnet"] != 200000 || got.WorkerWindow["opus"] != 400000 {
		t.Errorf("window %v", got.WorkerWindow)
	}
	if got.ReadBudget != 8 || got.Launcher != "auto" {
		t.Errorf("defaults lost: %+v", got)
	}
}

func TestConfigBadFile(t *testing.T) {
	dir := isolate(t)
	p := filepath.Join(dir, "quartermaster", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err == nil {
		t.Fatal("want an error for a broken config file")
	}
	if !reflect.DeepEqual(c, Defaults()) {
		t.Errorf("broken file: got %+v, want the defaults", c)
	}
}

func TestConfigNullKeepsDefaults(t *testing.T) {
	dir := isolate(t)
	p := filepath.Join(dir, "quartermaster", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"privacy":{"clients":null},"worker":{"plugins":null},"rules":null,"project_plugins":null,"project_mcp":null,"worker_window":null,"notify":null,"up":{"claude_args":null}}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, Defaults()) {
		t.Errorf("nulls: got %+v, want the defaults", c)
	}
}

func TestKeyEnvFirst(t *testing.T) {
	isolate(t)
	c := Config{TypeSafeKey: "from-file"}
	if c.Key() != "from-file" {
		t.Errorf("file key: got %q", c.Key())
	}
	t.Setenv("TYPESAFE_API_KEY", "from-env")
	if c.Key() != "from-env" {
		t.Errorf("env key: got %q", c.Key())
	}
}

func TestReportWorkerMarkersDefaultEmptyAndLoad(t *testing.T) {
	if m := Defaults().Report.WorkerMarkers; m == nil || len(m) != 0 {
		t.Errorf("default markers = %#v, want an empty list", m)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"report":{"worker_markers":["^X"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil || len(c.Report.WorkerMarkers) != 1 {
		t.Errorf("markers = %v, err %v", c.Report.WorkerMarkers, err)
	}
}

func TestUpClaudeArgsDefaultEmptyAndLoad(t *testing.T) {
	if a := Defaults().Up.ClaudeArgs; a == nil || len(a) != 0 {
		t.Errorf("default up.claude_args = %#v, want an empty list", a)
	}
	dir := isolate(t)
	p := filepath.Join(dir, "quartermaster", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"up":{"claude_args":["--permission-mode","acceptEdits"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"--permission-mode", "acceptEdits"}; !reflect.DeepEqual(c.Up.ClaudeArgs, want) {
		t.Errorf("up.claude_args = %#v, want %#v", c.Up.ClaudeArgs, want)
	}
}

func TestUpCoordinatorTab(t *testing.T) {
	if got, err := Defaults().CoordinatorTab(); err != nil || got != "new" {
		t.Fatalf("default = %q, %v; want new", got, err)
	}
	for _, tc := range []struct {
		json string
		want string
		bad  bool
	}{
		{`{"up":{"coordinator_tab":"here"}}`, "here", false},
		{`{"up":{"coordinator_tab":"new"}}`, "new", false},
		{`{"up":{"coordinator_tab":""}}`, "new", false},
		{`{"up":{"coordinator_tab":null}}`, "new", false},
		{`{"up":{"coordinator_tab":"Here"}}`, "", true},
		{`{"up":{"coordinator_tab":"tab"}}`, "", true},
	} {
		dir := isolate(t)
		p := filepath.Join(dir, "quartermaster", "config.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(tc.json), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load()
		if err != nil {
			t.Fatalf("%s: load: %v", tc.json, err)
		}
		got, err := c.CoordinatorTab()
		if (err != nil) != tc.bad || got != tc.want {
			t.Errorf("%s: CoordinatorTab() = %q, %v; want %q, bad=%v", tc.json, got, err, tc.want, tc.bad)
		}
	}
}

func TestHandoffShare(t *testing.T) {
	c := Defaults()
	if v, err := c.HandoffShare(); err != nil || v != 0.85 {
		t.Fatalf("unset: %v %v", v, err)
	}
	for _, tc := range []struct {
		json string
		want float64
		bad  bool
	}{
		{`{"worker":{"handoff_percent":70}}`, 0.70, false},
		{`{"worker":{"handoff_percent":99}}`, 0.99, false},
		{`{"worker":{"handoff_percent":1}}`, 0.01, false},
		{`{"worker":{"handoff_percent":0}}`, 0.85, true},
		{`{"worker":{"handoff_percent":100}}`, 0.85, true},
		{`{"worker":{"handoff_percent":-5}}`, 0.85, true},
		{`{"worker":{}}`, 0.85, false},
	} {
		var c Config
		if err := json.Unmarshal([]byte(tc.json), &c); err != nil {
			t.Fatalf("%s: %v", tc.json, err)
		}
		v, err := c.HandoffShare()
		if (err != nil) != tc.bad || v != tc.want {
			t.Fatalf("%s: %v %v", tc.json, v, err)
		}
		if tc.bad && !strings.Contains(err.Error(), "worker.handoff_percent") {
			t.Errorf("%s: error %q does not name the key", tc.json, err)
		}
	}
}

func TestSilentThreshold(t *testing.T) {
	c := Defaults()
	if d, err := c.SilentThreshold(); err != nil || d != 10*time.Minute {
		t.Fatalf("unset: %v %v", d, err)
	}
	for _, tc := range []struct {
		json string
		want time.Duration
		bad  bool
	}{
		{`{"watch":{"silent_minutes":3}}`, 3 * time.Minute, false},
		{`{"watch":{"silent_minutes":0}}`, 0, true},
		{`{"watch":{"silent_minutes":-1}}`, 0, true},
		{`{"watch":{"silent_minutes":9223372036854775807}}`, 0, true},
		{`{"watch":{}}`, 10 * time.Minute, false},
	} {
		var c Config
		if err := json.Unmarshal([]byte(tc.json), &c); err != nil {
			t.Fatalf("%s: %v", tc.json, err)
		}
		d, err := c.SilentThreshold()
		if (err != nil) != tc.bad || (!tc.bad && d != tc.want) {
			t.Fatalf("%s: %v %v", tc.json, d, err)
		}
	}
}

func TestCheckinInterval(t *testing.T) {
	c := Defaults()
	if d, err := c.CheckinInterval(); err != nil || d != 15*time.Minute {
		t.Fatalf("unset: %v %v", d, err)
	}
	for _, tc := range []struct {
		json string
		want time.Duration
		bad  bool
	}{
		{`{"watch":{"checkin_minutes":3}}`, 3 * time.Minute, false},
		{`{"watch":{"checkin_minutes":0}}`, 0, false},
		{`{"watch":{"checkin_minutes":-1}}`, 0, true},
		{`{"watch":{"checkin_minutes":9223372036854775807}}`, 0, true},
		{`{"watch":{}}`, 15 * time.Minute, false},
	} {
		var c Config
		if err := json.Unmarshal([]byte(tc.json), &c); err != nil {
			t.Fatalf("%s: %v", tc.json, err)
		}
		d, err := c.CheckinInterval()
		if (err != nil) != tc.bad || (!tc.bad && d != tc.want) {
			t.Fatalf("%s: %v %v", tc.json, d, err)
		}
		if tc.bad && !strings.Contains(err.Error(), "watch.checkin_minutes") {
			t.Fatalf("%s: error %q does not name the key", tc.json, err)
		}
	}
}

func TestSilentMinutesWrongTypeFailsLikeOtherKeys(t *testing.T) {
	// A wrongly typed key fails the whole file, as read_budget does.
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, body := range []string{`{"read_budget":"8"}`, `{"watch":{"silent_minutes":"7"}}`} {
		if err := os.MkdirAll(filepath.Join(dir, "quartermaster"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "quartermaster", "config.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(); err == nil {
			t.Fatalf("%s: no error", body)
		}
	}
}

func TestConfigBadPseudonym(t *testing.T) {
	cases := []struct{ name, clients, want string }{
		{"empty replace", `[{"pattern":"acme","replace":""}]`, `privacy.clients[0]: replace is empty`},
		{"pattern matching empty text", `[{"pattern":"acme","replace":"ClientA"},{"pattern":"a*","replace":"ClientB"}]`, `privacy.clients[1]: pattern matches empty text`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := isolate(t)
			p := filepath.Join(dir, "quartermaster", "config.json")
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			body := `{"privacy":{"local_model":"required","clients":` + c.clients + `}}`
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := Load()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want one saying %q", err, c.want)
			}
			// The config comes back as read, so a caller that runs on it after
			// the error keeps every client name and the local-model setting.
			if got.Privacy.LocalModel != "required" || len(got.Privacy.Clients) == 0 {
				t.Errorf("config = %+v, want it as read", got.Privacy)
			}
		})
	}
}

// models pins a routing name to a model id; without it qm passes the name,
// which Claude Code resolves to its current version.
func TestModels(t *testing.T) {
	d := Defaults()
	if len(d.Models) != 0 || d.Models == nil {
		t.Errorf("default models = %v, want an empty map", d.Models)
	}
	if got := d.ModelID("opus"); got != "opus" {
		t.Errorf("ModelID(opus) with no pin = %q", got)
	}
	if err := d.ValidateModels(); err != nil {
		t.Errorf("defaults: %v", err)
	}
	c := Defaults()
	c.Models = map[string]string{"opus": "claude-opus-5-5", "sonnet": "us.anthropic.claude-sonnet-5-5", "fable": "opus[1m]"}
	if err := c.ValidateModels(); err != nil {
		t.Errorf("valid pins: %v", err)
	}
	if c.ModelID("opus") != "claude-opus-5-5" || c.ModelID("haiku") != "haiku" {
		t.Errorf("ModelID = %q, %q", c.ModelID("opus"), c.ModelID("haiku"))
	}
	for _, tc := range []struct {
		models map[string]string
		want   string
	}{
		{map[string]string{"gpt": "x"}, `models has "gpt"; its keys are fable, haiku, opus, sonnet`},
		{map[string]string{"opus": ""}, `models.opus is ""`},
		{map[string]string{"opus": "--dangerously-skip-permissions"}, `models.opus is "--dangerously-skip-permissions"`},
		{map[string]string{"opus": "claude opus"}, `models.opus is "claude opus"`},
		{map[string]string{"opus": "a;b"}, `models.opus is "a;b"`},
		{map[string]string{"opus": "opus[1m"}, `models.opus is "opus[1m"`},
		{map[string]string{"opus": "opus]1m["}, `models.opus is "opus]1m["`},
		{map[string]string{"opus": "opus[1m]x"}, `models.opus is "opus[1m]x"`},
		{map[string]string{"opus": "claude-opus-5-5\n--effort"}, `models.opus is "claude-opus-5-5\n--effort"`},
	} {
		c := Defaults()
		c.Models = tc.models
		if err := c.ValidateModels(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("models %v: error %v, want it to hold %q", tc.models, err, tc.want)
		}
	}
	// A file that sets none keeps the empty default; one that sets some is read.
	dir := isolate(t)
	p := filepath.Join(dir, "quartermaster", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"models":{"opus":"claude-opus-5-5"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load()
	if err != nil || got.ModelID("opus") != "claude-opus-5-5" || got.ModelID("sonnet") != "sonnet" {
		t.Errorf("loaded: %v, %v", got.Models, err)
	}
}

func TestUpCoordinatorModel(t *testing.T) {
	names := `it must be one of fable, haiku, opus, sonnet, or ""`
	for _, tc := range []struct {
		json, model, fallback string
		wantErr               []string
	}{
		{`{}`, "fable", "opus", nil},
		{`{"up":{"coordinator_model":null,"coordinator_fallback":null}}`, "fable", "opus", nil},
		{`{"up":{"coordinator_model":"opus","coordinator_fallback":"sonnet"}}`, "opus", "sonnet", nil},
		{`{"up":{"coordinator_model":""}}`, "", "opus", nil},
		{`{"up":{"coordinator_fallback":""}}`, "fable", "", nil},
		{`{"up":{"coordinator_model":"gpt"}}`, "fable", "opus", []string{`up.coordinator_model is "gpt"`, names, `it is read as the default, "fable"`}},
		{`{"up":{"coordinator_fallback":"Opus"}}`, "fable", "opus", []string{`up.coordinator_fallback is "Opus"`, names, `it is read as the default, "opus"`}},
		{`{"up":{"coordinator_model":"a","coordinator_fallback":"b"}}`, "fable", "opus", []string{"up.coordinator_model", "up.coordinator_fallback"}},
	} {
		dir := isolate(t)
		p := filepath.Join(dir, "quartermaster", "config.json")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(tc.json), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load()
		if err != nil {
			t.Fatalf("%s: load: %v", tc.json, err)
		}
		model, modelErr := c.CoordinatorModel()
		fallback, fallbackErr := c.CoordinatorFallback()
		err = errors.Join(modelErr, fallbackErr)
		if model != tc.model || fallback != tc.fallback {
			t.Errorf("%s: model %q fallback %q; want %q, %q", tc.json, model, fallback, tc.model, tc.fallback)
		}
		if (err != nil) != (len(tc.wantErr) > 0) {
			t.Errorf("%s: err = %v", tc.json, err)
		}
		for _, w := range tc.wantErr {
			if err == nil || !strings.Contains(err.Error(), w) {
				t.Errorf("%s: err %v lacks %q", tc.json, err, w)
			}
		}
	}
}

func TestTintsDefaults(t *testing.T) {
	got, err := Defaults().Tints()
	if err != nil {
		t.Fatal(err)
	}
	want := Tints{Coordinator: "purple", Worker: "teal", Stopped: "orange", Silent: "yellow", Gone: "red"}
	if got != want {
		t.Errorf("Tints() = %+v, want %+v", got, want)
	}
}

func TestTintsFromFile(t *testing.T) {
	for _, tc := range []struct {
		name, json string
		want       Tints
	}{
		{"one key set, the rest default", `{"tint":{"worker":"blue"}}`,
			Tints{Coordinator: "purple", Worker: "blue", Stopped: "orange", Silent: "yellow", Gone: "red"}},
		{"empty means none", `{"tint":{"worker":"","gone":""}}`,
			Tints{Coordinator: "purple", Worker: "", Stopped: "orange", Silent: "yellow", Gone: ""}},
		{"names fold to lower case, hex too", `{"tint":{"coordinator":"Indigo","stopped":"#AbCdEf"}}`,
			Tints{Coordinator: "indigo", Worker: "teal", Stopped: "#abcdef", Silent: "yellow", Gone: "red"}},
		{"null keeps the default", `{"tint":{"worker":null}}`,
			Tints{Coordinator: "purple", Worker: "teal", Stopped: "orange", Silent: "yellow", Gone: "red"}},
		{"surrounding spaces are dropped", `{"tint":{"silent":" mint "}}`,
			Tints{Coordinator: "purple", Worker: "teal", Stopped: "orange", Silent: "mint", Gone: "red"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := Defaults()
			if err := json.Unmarshal([]byte(tc.json), &c); err != nil {
				t.Fatal(err)
			}
			got, err := c.Tints()
			if err != nil || got != tc.want {
				t.Errorf("Tints() = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestTintsBadColourKeepsDefaultAndNamesKey(t *testing.T) {
	c := Defaults()
	if err := json.Unmarshal([]byte(`{"tint":{"worker":"chartreuse","gone":"#abc","silent":"pink"}}`), &c); err != nil {
		t.Fatal(err)
	}
	got, err := c.Tints()
	want := Tints{Coordinator: "purple", Worker: "teal", Stopped: "orange", Silent: "pink", Gone: "red"}
	if got != want {
		t.Errorf("Tints() = %+v, want %+v (a bad colour falls back to its default, the others stand)", got, want)
	}
	if err == nil {
		t.Fatal("no error for two bad colours")
	}
	for _, w := range []string{"tint.worker", "chartreuse", "tint.gone", "#abc", "#rrggbb"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not mention %q", err, w)
		}
	}
	if strings.Contains(err.Error(), "tint.silent") {
		t.Errorf("error %q names a good key", err)
	}
}

func TestLoadDoesNotFailOnABadTint(t *testing.T) {
	dir := isolate(t)
	p := filepath.Join(dir, "quartermaster", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"tint":{"worker":"chartreuse"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err != nil {
		t.Fatalf("Load = %v; a bad tint must not stop a command that works without it", err)
	}
}

func TestSaveLeavesUnsetTintsOut(t *testing.T) {
	isolate(t)
	c := Defaults()
	if err := Save(c); err != nil {
		t.Fatal(err)
	}
	p, _ := Path()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "purple") || strings.Contains(string(b), "teal") {
		t.Errorf("Save wrote the default palette, so a later change of it would not reach this user:\n%s", b)
	}
}

// A model left to the default is not written, so a later default reaches
// this user; an empty one is the user's choice and stays.
func TestSaveKeepsCoordinatorModelUnset(t *testing.T) {
	isolate(t)
	if err := Save(Defaults()); err != nil {
		t.Fatal(err)
	}
	p, _ := Path()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "coordinator_model") || strings.Contains(string(b), "coordinator_fallback") {
		t.Errorf("Save wrote the default model:\n%s", b)
	}
	if err := os.WriteFile(p, []byte(`{"up":{"coordinator_model":""}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(c); err != nil {
		t.Fatal(err)
	}
	if c, err = Load(); err != nil {
		t.Fatal(err)
	}
	if m, err := c.CoordinatorModel(); m != "" || err != nil {
		t.Errorf("model %q, %v after a save of an empty one", m, err)
	}
}

func TestCodexUsageRead(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		v    *bool
		want bool
	}{{nil, true}, {&yes, true}, {&no, false}} {
		var c Config
		c.Codex.UsageRead = tc.v
		if c.CodexUsageRead() != tc.want {
			t.Errorf("usage_read %v: not %v", tc.v, tc.want)
		}
	}
}

func TestWaitingThresholdAndDoneReminder(t *testing.T) {
	c := Defaults()
	if d, err := c.WaitingThreshold(); err != nil || d != 60*time.Minute {
		t.Fatalf("waiting unset: %v %v", d, err)
	}
	if d, err := c.DoneReminder(); err != nil || d != 30*time.Minute {
		t.Fatalf("reminder unset: %v %v", d, err)
	}
	for _, key := range []string{"waiting_minutes", "done_reminder_minutes"} {
		for _, tc := range []struct {
			value string
			want  time.Duration
			bad   bool
		}{
			{"3", 3 * time.Minute, false},
			{"0", 0, false}, // no bound, no reminder
			{"-1", 0, true},
			{"9223372036854775807", 0, true},
		} {
			var c Config
			js := `{"watch":{"` + key + `":` + tc.value + `}}`
			if err := json.Unmarshal([]byte(js), &c); err != nil {
				t.Fatalf("%s: %v", js, err)
			}
			var d time.Duration
			var err error
			if key == "waiting_minutes" {
				d, err = c.WaitingThreshold()
			} else {
				d, err = c.DoneReminder()
			}
			if (err != nil) != tc.bad || (!tc.bad && d != tc.want) {
				t.Fatalf("%s: %v %v", js, d, err)
			}
			if got := c.ValidateWatch(); (got != nil) != tc.bad {
				t.Fatalf("%s: ValidateWatch %v", js, got)
			}
		}
	}
}

func TestValidateWatchChecksEveryWatchKey(t *testing.T) {
	if err := Defaults().ValidateWatch(); err != nil {
		t.Fatal(err)
	}
	for _, js := range []string{`{"watch":{"silent_minutes":0}}`, `{"watch":{"checkin_minutes":-1}}`} {
		var c Config
		if err := json.Unmarshal([]byte(js), &c); err != nil {
			t.Fatal(err)
		}
		if c.ValidateWatch() == nil {
			t.Fatalf("%s accepted", js)
		}
	}
}

func TestReviewsDays(t *testing.T) {
	for _, tc := range []struct {
		text string
		want int
		ok   bool
	}{{`{}`, 30, true}, {`{"clean":{"reviews_days":0}}`, 0, true}, {`{"clean":{"reviews_days":7}}`, 7, true},
		{`{"clean":{"reviews_days":-1}}`, 0, false}, {`{"clean":{"reviews_days":9000000000000}}`, 0, false}} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(tc.text), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := LoadFrom(path)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := c.ReviewsDays(); got != tc.want || (err == nil) != tc.ok {
			t.Errorf("%s: %d, %v", tc.text, got, err)
		}
	}
}
