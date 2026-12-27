package gitcmd

import (
	"strings"
	"unicode/utf8"
)

// ValidBranch says whether b is a branch name qm passes to git and gh: a
// name git takes as a ref, which starts no option and no flag.
func ValidBranch(b string) bool {
	if b == "" || b == "@" || strings.HasPrefix(b, "-") || strings.HasPrefix(b, "/") || strings.HasSuffix(b, "/") ||
		strings.HasSuffix(b, ".") || strings.Contains(b, "..") || strings.Contains(b, "//") || strings.Contains(b, "@{") {
		return false
	}
	for i := 0; i < len(b); i++ {
		if c := b[i]; c <= ' ' || c == 0x7f || strings.IndexByte("~^:?*[\\", c) >= 0 {
			return false
		}
	}
	for part := range strings.SplitSeq(b, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// FinishBranch says whether qm finish takes b as a worker's branch: a
// ValidBranch other than HEAD that a Record keeps as it is (valid UTF-8).
func FinishBranch(b string) bool {
	return b != "HEAD" && utf8.ValidString(b) && ValidBranch(b)
}
