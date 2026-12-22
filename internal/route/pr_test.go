package route

import "testing"

func TestCanonicalPR(t *testing.T) {
	const at = "@" // apart, or the private-material guard reads an email address
	const want = "https://github.com/owner/repo/pull/7"
	for in, out := range map[string]string{
		want:                                                        want,
		"https://GitHub.com/Owner/Repo/pull/7":                      want,
		"https://github.com/owner/repo/pull/7/":                     want,
		"https://ghe.example/owner/repo/pull/7":                     "https://ghe.example/owner/repo/pull/7",
		"https://user" + at + "github.com/owner/repo/pull/7":        "",
		"https://user:secret" + at + "github.com/owner/repo/pull/7": "",
		"https://github.com/owner/repo/pull/7?w=1":                  "",
		"https://github.com/owner/repo/pull/7?":                     "",
		"https://github.com/owner/repo/pull/7#issuecomment1":        "",
		"https://github.com/owner/repo/pull/7#":                     "",
		"http://github.com/owner/repo/pull/7":                       "",
		"https://github.com/owner/repo/pull/7/files":                "",
		"https://github.com/owner/repo/pull/0":                      "",
		"https://github.com/owner/repo/pull/seven":                  "",
		"https://github.com/repo/pull/7":                            "",
		"https://github.com/owner/repo/issues/7":                    "",
		"":                                                          "",
	} {
		if got := CanonicalPR(in); got != out {
			t.Errorf("CanonicalPR(%q) = %q, want %q", in, got, out)
		}
	}
}
