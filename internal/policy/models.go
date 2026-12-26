package policy

// ModelNames are the model names routing uses, sorted. qm passes a name to
// claude --model as it is: Claude Code resolves it to the current version of
// that model, so a new version needs no new qm. The config's models pins a
// name to one model id.
var ModelNames = []string{"fable", "haiku", "opus", "sonnet"}

// ClaudeEfforts are the efforts qm starts a Claude session with.
var ClaudeEfforts = []string{"low", "medium", "high", "xhigh", "max"}
