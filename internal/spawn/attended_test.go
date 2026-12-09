package spawn

import (
	"strings"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/route"
)

// An attended worker's line carries AttendedEnv, at its launch and its
// resume, under every launcher; a quiet one's never does. The worker's qm
// reads it to put the worker's questions on the list (#186).
func TestAttendedEnvInLaunchAndResume(t *testing.T) {
	hermetic(t)
	spawnerPath = func() string { return "/usr/bin" }
	p, _ := profileFor(t, "opus", "high", nil)
	tier := route.Tier{Model: "opus", Effort: "high"}
	const id = "00000000-0000-4000-8000-000000000004"
	brief, err := WriteBrief(id, []byte("Do it.\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, attended := range []bool{true, false} {
		p.Attended = attended
		for name, s := range map[string]string{
			"launch": LaunchScript(p, tier, "task-a", id, "/work/a", brief, "/opt/qm/bin"),
			"resume": ResumeScript(p, tier, "task-a", id, "/work/a", "/opt/qm/bin"),
		} {
			if got := strings.Contains(s, " "+AttendedEnv+"=1 "); got != attended {
				t.Errorf("attended %v, %s script has %s = %v:\n%s", attended, name, AttendedEnv, got, s)
			}
		}
	}
}
