package qpage

import (
	"testing"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/questions"
)

// An attended worker's question carries its asker to the page; the
// coordinator's carries none (#186).
func TestItemsCarryTheAsker(t *testing.T) {
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	qs := []questions.Question{
		{ID: "a1", Title: "Worker's", Created: at, State: questions.StateOpen, Asker: "api-worker"},
		{ID: "a2", Title: "Mine", Created: at, State: questions.StateOpen},
	}
	got := Items(qs, time.Time{})
	if len(got) != 2 || got[0].Asker != "api-worker" || got[1].Asker != "" {
		t.Fatalf("items %+v", got)
	}
}
