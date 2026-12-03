#!/usr/bin/env bash
# check-conflicts_test.sh — tests of check-conflicts.sh, in throwaway
# repositories. The markers are built here, never written as lines of this file:
# the check reads this file too.
set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/check-conflicts.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

open="$(printf '<%.0s' 1 2 3 4 5 6 7) HEAD"
middle="$(printf '=%.0s' 1 2 3 4 5 6 7)"
close="$(printf '>%.0s' 1 2 3 4 5 6 7) origin/main"

failures=0

# repo NAME: a fresh repository; the test runs in it.
repo() {
	cd "$tmp"
	git init -q "$1"
	cd "$1"
}

# expect NAME WANT_STATUS [TEXT]: run the check here; its status must be
# WANT_STATUS and, with TEXT, its output must hold it.
expect() {
	local name="$1" want="$2" text="${3:-}" out status=0
	out="$(bash "$script" 2>&1)" || status=$?
	if [ "$status" != "$want" ] || { [ -n "$text" ] && ! grep -qF -- "$text" <<<"$out"; }; then
		echo "FAIL $name: status $status (want $want), output:" >&2
		printf '%s\n' "$out" >&2
		failures=$((failures + 1))
	fi
}

repo clean
printf 'Title\n%s\n\ntext\n' "$middle" >README.md
git add README.md
expect "a heading underline alone is no marker" 0

repo conflict
printf 'a\n%s\nours\n%s\ntheirs\n%s\n' "$open" "$middle" "$close" >README.md
git add README.md
expect "a conflict fails" 1 "README.md:2:"
expect "its middle line is named" 1 "README.md:4:"
expect "its end is named" 1 "README.md:6:"

repo open-only
printf '%s\n' "$open" >a.txt
git add a.txt
expect "a left-over start fails" 1 "a.txt:1:"

repo close-only
printf '%s\n' "$close" >a.txt
git add a.txt
expect "a left-over end fails" 1 "a.txt:1:"

repo crlf
printf '%s\r\nours\r\n%s\r\ntheirs\r\n%s\r\n' "$open" "$middle" "$close" >a.txt
git -c core.autocrlf=false add a.txt
expect "CRLF lines are markers too" 1 "a.txt:3:"

repo middle-of-line
printf 'say %s and %s\n  %s\n' "$open" "$close" "$open" >a.txt
git add a.txt
expect "a marker inside a line is none" 0

repo untracked
printf '%s\n' "$open" >a.txt
expect "an untracked file is not read" 0

repo binary
printf '\0\n%s\n' "$open" >a.bin
git add a.bin
expect "a binary file is not read" 0

repo subfolder
mkdir sub 'with space'
printf '%s\n' "$open" >'with space/a.txt'
git add .
cd sub
expect "the whole tree is read from a subfolder" 1 "with space/a.txt:1:"

repo allowed
mkdir -p scripts testdata
printf '%s\n' "$open" >testdata/fixture.txt
printf '# fixtures\ntestdata/fixture.txt\n' >scripts/conflict-markers.allow
git add .
expect "a listed fixture is kept" 0
printf '%s\n' "$open" >testdata/other.txt
git add testdata/other.txt
expect "an unlisted file still fails" 1 "testdata/other.txt:1:"

repo allowed-folder
mkdir -p scripts testdata
printf '%s\n' "$open" >testdata/fixture.txt
printf 'testdata\n' >scripts/conflict-markers.allow
git add .
expect "a listed folder is no fixture: its files are read" 1 "testdata/fixture.txt:1:"

repo no-diff
printf '*.txt -diff\n' >.gitattributes
printf '%s\n' "$open" >a.txt
git add .
expect "a text file marked -diff is read" 1 "a.txt:1:"

repo unreadable
printf 'text\n' >a.txt
git add a.txt
chmod 000 a.txt
if [ -r a.txt ]; then
	echo "skip: a file of mode 000 is readable here (root)" >&2
else
	expect "a file it cannot read fails the check, not passes it" 2 "a.txt"
fi
chmod 600 a.txt

repo newline-path
printf 'text\n' >"$(printf 'a\nb.txt')"
git add .
expect "a tracked path with a newline stops the check" 2 "newline"

repo unreachable
mkdir locked
printf 'text\n' >locked/a.txt
git add .
chmod 000 locked
if [ -x locked ]; then
	echo "skip: a folder of mode 000 is searchable here (root)" >&2
else
	expect "a file it cannot reach is no deleted file: the check fails" 2 "locked/a.txt"
fi
chmod 700 locked

repo deleted
printf 'text\n' >a.txt
git add a.txt
rm a.txt
expect "a tracked file deleted in the tree is skipped" 0

repo stale
mkdir scripts
printf 'testdata/gone.txt\n' >scripts/conflict-markers.allow
git add .
expect "a listed file that is not tracked fails" 1 "testdata/gone.txt"

cd "$tmp"
mkdir no-repo
cd no-repo
GIT_CEILING_DIRECTORIES="$tmp" expect "outside a repository it fails, not passes" 2

if [ "$failures" != 0 ]; then
	echo "check-conflicts_test: $failures failed" >&2
	exit 1
fi
echo "check-conflicts_test: ok"
