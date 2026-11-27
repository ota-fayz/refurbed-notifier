#!/usr/bin/env bash
# Module-level checks for the LANG acceptance criteria (spec §5.8 steps 6-8).
#
#   scripts/lang-checks.sh lang1   standard-library-only runtime (LANG-1)
#   scripts/lang-checks.sh lang2   test-only dependencies stay test-only (LANG-2)
#   scripts/lang-checks.sh lang3   go directive is 1.26 (LANG-3)
#   scripts/lang-checks.sh all     all three, in order
#
# Run from the module root. Exits non-zero, naming the offending items, on
# any violation.
set -euo pipefail

required_go_directive="1.26"
justification_file="docs/test-dependencies.md"

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

# go.mod as JSON, read directly from the file (no module loading, so go.work
# and GOFLAGS cannot change what is checked). The layout is encoding/json's
# tab-indented output, so top-level keys sit at one tab and Require entries'
# fields at three.
modjson="$(go mod edit -json)"

# Value of a top-level string key, e.g. "Go".
mod_top_string() {
	printf '%s\n' "$modjson" | awk -v key="$1" '
		$0 ~ "^\t\"" key "\": \"" { sub("^\t\"" key "\": \"", ""); sub("\",?$", ""); print; exit }'
}

# Path of every require directive, direct and // indirect alike.
mod_requires() {
	printf '%s\n' "$modjson" | awk '
		/^\t"Require": \[/ { in_req = 1; next }
		in_req && /^\t\]/ { in_req = 0 }
		in_req && /^\t\t\t"Path": "/ { sub(/^\t\t\t"Path": "/, ""); sub(/",?$/, ""); print }'
}

module="$(printf '%s\n' "$modjson" | awk '
	/^\t"Module": \{/ { in_mod = 1; next }
	in_mod && /^\t\t"Path": "/ { sub(/^\t\t"Path": "/, ""); sub(/",?$/, ""); print; exit }')"
[ -n "$module" ] || fail "could not read the module path from go.mod"

# LANG-1: the production dependency closure of the library and the
# executable contains only standard-library packages and this module's own
# packages.
lang1() {
	local outside
	outside="$(go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' . ./cmd/notify |
		awk -v m="$module" 'NF && $0 != m && index($0, m "/") != 1')"
	if [ -n "$outside" ]; then
		fail "LANG-1: non-standard packages outside $module in the runtime closure:
$outside"
	fi
	echo "LANG-1 ok: runtime closure is standard library plus $module"
}

# LANG-2: go.mod has no require directives. If one is ever added (direct or
# // indirect), no third-party module may be reachable from non-test code, and
# the justification file must name each required module path, as a whole
# word, on a line that also names an acceptance criterion.
lang2() {
	local requires production req
	requires="$(mod_requires)"
	if [ -z "$requires" ]; then
		echo "LANG-2 ok: go.mod has no require directives"
		return
	fi

	# Modules reachable from any non-test package of this module.
	production="$(go list -deps -f '{{with .Module}}{{.Path}}{{end}}' ./... |
		awk -v m="$module" 'NF && $0 != m' | sort -u)"
	if [ -n "$production" ]; then
		fail "LANG-2: third-party modules reachable from non-test code:
$production"
	fi

	[ -f "$justification_file" ] ||
		fail "LANG-2: go.mod has require directives but $justification_file is missing"
	for req in $requires; do
		awk -v req="$req" '
			/(LIB|EXE|LANG)-[A-Za-z0-9]+/ {
				n = split($0, tok, /[^A-Za-z0-9._~\/-]+/)
				for (i = 1; i <= n; i++) {
					t = tok[i]
					sub(/\.+$/, "", t) # sentence-final full stop
					if (t == req) { found = 1; exit }
				}
			}
			END { exit !found }' "$justification_file" ||
			fail "LANG-2: $justification_file has no line naming $req together with an acceptance criterion"
	done
	echo "LANG-2 ok: test-only modules justified: $(echo "$requires" | tr '\n' ' ')"
}

# LANG-3: the go directive is exactly the supported minimum.
lang3() {
	local directive
	directive="$(mod_top_string Go)"
	[ "$directive" = "$required_go_directive" ] ||
		fail "LANG-3: go directive is \"$directive\", want \"$required_go_directive\""
	echo "LANG-3 ok: go directive is $directive"
}

case "${1:-}" in
lang1) lang1 ;;
lang2) lang2 ;;
lang3) lang3 ;;
all) lang1 && lang2 && lang3 ;;
*)
	echo "usage: $0 lang1|lang2|lang3|all" >&2
	exit 2
	;;
esac
