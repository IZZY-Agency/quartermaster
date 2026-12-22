package route

import (
	"regexp"
	"strings"
)

// prAddress is a pull request's page and nothing else: no user info, port,
// query, fragment or further path.
var prAddress = regexp.MustCompile(`^https://([a-z0-9.-]+)/([a-z0-9_.-]+)/([a-z0-9_.-]+)/pull/([1-9][0-9]*)/?$`)

// CanonicalPR is the one identity of the pull request at address u, which the
// decision log records and qm report joins on: host and repository in lower
// case, the number, no trailing slash. It is "" for any other address.
func CanonicalPR(u string) string {
	m := prAddress.FindStringSubmatch(strings.ToLower(u))
	if m == nil {
		return ""
	}
	return "https://" + m[1] + "/" + m[2] + "/" + m[3] + "/pull/" + m[4]
}
