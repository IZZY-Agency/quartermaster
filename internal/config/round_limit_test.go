package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRoundLimit(t *testing.T) {
	for _, tc := range []struct {
		json string
		want int
		bad  bool
	}{
		{`{}`, 3, false},
		{`{"review":{}}`, 3, false},
		{`{"review":{"round_limit":0}}`, 0, false},
		{`{"review":{"round_limit":1}}`, 1, false},
		{`{"review":{"round_limit":12}}`, 12, false},
		{`{"review":{"round_limit":-1}}`, 3, true},
	} {
		c := Defaults()
		if err := json.Unmarshal([]byte(tc.json), &c); err != nil {
			t.Fatal(err)
		}
		got, err := c.RoundLimit()
		if got != tc.want || (err != nil) != tc.bad {
			t.Errorf("%s: RoundLimit() = %d, %v; want %d, error %v", tc.json, got, err, tc.want, tc.bad)
		}
		if tc.bad && !strings.Contains(err.Error(), "review.round_limit is -1; it must be a whole number of at least 0") {
			t.Errorf("%s: error %q does not name the key and the range", tc.json, err)
		}
	}
}

// The limit is left out of the defaults, so qm init does not write it.
func TestRoundLimitNotInDefaults(t *testing.T) {
	b, err := json.Marshal(Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "round_limit") {
		t.Errorf("the defaults write round_limit: %s", b)
	}
}

func TestReviewMemory(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{}`, true},
		{`{"review":{"round_limit":2}}`, true},
		{`{"review":{"memory":true}}`, true},
		{`{"review":{"memory":false}}`, false},
	} {
		c := Defaults()
		if err := json.Unmarshal([]byte(tc.body), &c); err != nil {
			t.Fatal(err)
		}
		if got := c.ReviewMemory(); got != tc.want {
			t.Errorf("%s: ReviewMemory %v, want %v", tc.body, got, tc.want)
		}
	}
}
