#!/usr/bin/env bash
# check-conflicts.sh — fail when a tracked text file holds a merge conflict
# marker: a line that starts with seven "<" or seven ">" and a space (with the
# branch's name after it), or a line of seven "=" between the two. Seven "=" on
# their own elsewhere are a heading's underline and pass. The files are read
# from the working tree; untracked and binary (holding a NUL byte) files are
# not, and git's attributes do not change that. A file it cannot read fails it.
#
# A test fixture that needs a marker is listed in scripts/conflict-markers.allow
# of the repository: one path from its top per line, "#" comments. A listed path
# that is not tracked fails, so the list does not outlive its fixtures.
#
# Exit 1 when there is a marker or a stale entry, 2 when it cannot check.
set -euo pipefail

top="$(git rev-parse --show-toplevel)" || {
	echo "check-conflicts: not in a git repository" >&2
	exit 2
}
cd "$top"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# The tracked files, one per NUL. A failure to list them is a failure to check.
if ! git ls-files -z >"$work/tracked"; then
	echo "check-conflicts: git ls-files failed" >&2
	exit 2
fi

# A path with a newline is refused: the rest of the check lists paths one per
# line, and this repository has no such path and wants none.
if [ "$(LC_ALL=C tr -dc '\n' <"$work/tracked" | wc -c)" -ne 0 ]; then
	echo "check-conflicts: a tracked path holds a newline; rename it (git ls-files -z shows it)" >&2
	exit 2
fi

# missing PATH: PATH is confirmed absent from the tree, and not just out of
# reach (a folder on its way that cannot be searched).
missing() {
	local dir
	dir="$(dirname -- "$1")"
	while [ "$dir" != . ] && [ "$dir" != / ]; do
		[ -x "$dir" ] || return 1
		dir="$(dirname -- "$dir")"
	done
	[ ! -e "$1" ] && [ ! -L "$1" ]
}

# The allow list, matched by exact path: a folder or a pattern keeps nothing.
allow=scripts/conflict-markers.allow
status=0
: >"$work/allowed"
if [ -f "$allow" ]; then
	while IFS= read -r path || [ -n "$path" ]; do
		case "$path" in '' | '#'*) continue ;; esac
		if ! tr '\0' '\n' <"$work/tracked" | grep -qxF -- "$path"; then
			echo "check-conflicts: $allow lists $path, which is not a tracked file" >&2
			status=1
			continue
		fi
		printf '%s\n' "$path" >>"$work/allowed"
	done <"$allow"
fi

# The files to read: tracked, not allowed, not a symbolic link, and not
# deleted in the tree. A file that cannot be reached is no deleted one: it
# fails the check below.
: >"$work/read"
while IFS= read -r -d '' file; do
	if grep -qxF -- "$file" "$work/allowed"; then
		continue
	fi
	if [ -L "$file" ] || missing "$file"; then
		continue
	fi
	printf '%s\0' "$file" >>"$work/read"
done <"$work/tracked"

# The files with a start or an end of a conflict; only in these is a line of
# "=" looked at. Plain grep, so git's attributes cannot hide a file; it fails
# (2) on a file it cannot read, and so does the check.
#
# xargs says 123 when grep said 1 (no match) or 2 (an error) for some batch,
# so an error is told by what grep wrote on stderr; any other status but 0
# and 1 is xargs's own failure.
rc=0
: >"$work/found"
: >"$work/errors"
[ -s "$work/read" ] && LC_ALL=C xargs -0 grep -l -E '^(<{7}|>{7}) ' -- <"$work/read" >"$work/found" 2>"$work/errors" || rc=$?
case "$rc" in 0 | 1 | 123) ;; *) echo "check-conflicts: xargs failed ($rc)" >>"$work/errors" ;; esac
if [ -s "$work/errors" ]; then
	cat "$work/errors" >&2
	echo "check-conflicts: could not read every tracked file" >&2
	exit 2
fi

while IFS= read -r file; do
	# One read of the file: it is told binary (a NUL byte, its bytes are no
	# lines) and scanned from the same copy.
	if ! cat -- "$file" >"$work/copy"; then
		echo "check-conflicts: could not read $file" >&2
		exit 2
	fi
	if LC_ALL=C tr -d '\000' <"$work/copy" | cmp -s - "$work/copy"; then
		FILE="$file" awk '
			{ line = $0; sub(/\r$/, "", line) }
			line ~ /^<<<<<<< / { print ENVIRON["FILE"] ":" NR ": " line; open = 1; next }
			line ~ /^>>>>>>> / { print ENVIRON["FILE"] ":" NR ": " line; open = 0; next }
			open && line == "=======" { print ENVIRON["FILE"] ":" NR ": " line }
		' "$work/copy" >&2
		status=1
	fi
done <"$work/found"

if [ "$status" != 0 ]; then
	echo "check-conflicts: resolve the conflict, or list a fixture that needs its markers in $allow" >&2
	exit 1
fi
echo "check-conflicts: no conflict markers in tracked files"
