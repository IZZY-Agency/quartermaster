package hooks

import "testing"

// In an attended worker the ask gate and the question list decide as in the
// coordinator (#186); in a quiet worker (QM_ATTENDED unset) neither runs and
// Jev is not called: the worker asks the coordinator by message.
func TestAskGateInAttendedWorkerOnly(t *testing.T) {
	for _, tc := range []struct {
		name, attended string
		want           string
	}{
		{"attended", "1", questionListReason},
		{"quiet", "", ""},
	} {
		for _, event := range []string{"tool", "stop"} {
			t.Run(tc.name+"/"+event, func(t *testing.T) {
				cfg := listSetup(t)
				t.Setenv("QM_ROLE", "worker")
				t.Setenv("QM_SESSION_NAME", "api-worker")
				t.Setenv("QM_ATTENDED", tc.attended)
				useJevState(t, jevPasses)
				out := fireInput(t, cfg, "ask-gate", listCall(event, "peer", listQuestion))
				assertReason(t, event, out, tc.want)
			})
		}
	}
}

// Jev refuses in an attended worker as in the coordinator.
func TestAskGateJevInAttendedWorker(t *testing.T) {
	cfg := listSetup(t)
	t.Setenv("QM_ROLE", "worker")
	t.Setenv("QM_ATTENDED", "1")
	useJevState(t, jevRefuses)
	assertReason(t, "tool", fireInput(t, cfg, "ask-gate", listCall("tool", "owner", listQuestion)), askGateReason)
}

// A reviewer is never attended, whatever its environment says.
func TestAskGateSilentForAReviewer(t *testing.T) {
	cfg := listSetup(t)
	t.Setenv("QM_ROLE", "reviewer")
	t.Setenv("QM_ATTENDED", "1")
	useJevState(t, jevRefuses)
	assertReason(t, "tool", fireInput(t, cfg, "ask-gate", listCall("tool", "peer", listQuestion)), "")
}
