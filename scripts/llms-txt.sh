#!/bin/sh
# Usage: llms-txt.sh <docs-dir> <out-dir> <docs-site-url>; writes llms.txt and llms-full.txt.
set -eu
export LC_ALL=C

[ "$#" -eq 3 ] || { echo "usage: $0 <docs-dir> <out-dir> <docs-site-url>" >&2; exit 2; }
docs=${1%/}
out=${2%/}
site=${3%/}
base=$site/docs/v/current
[ -d "$docs" ] || { echo "no such directory: $docs" >&2; exit 1; }
mkdir -p "$out"

body() { awk 'NR == 1 && $0 == "---" { fm = 1; next } fm && $0 == "---" { fm = 0; next } !fm' "$1"; }

title() {
	t=$(body "$1" | sed -n 's/^# //p' | sed -n 1p)
	[ -n "$t" ] || t=$(basename "$1" .md)
	printf '%s' "$t"
}

summary() {
	body "$1" | awk '
		/^```/ { code = !code; next }
		code { next }
		/^[[:space:]]*$/ { if (para != "") exit; next }
		/^#/ || /^[|>-]/ || /^[[:space:]]*[-*] / { if (para != "") exit; next }
		{ para = para (para == "" ? "" : " ") $0 }
		END { print para }' |
		sed -e 's/\[\([^]]*\)\]([^)]*)/\1/g' -e 's/[*`]//g' |
		awk '{
			s = $0
			if (match(s, /[.!?]([[:space:]]|$)/)) s = substr(s, 1, RSTART)
			if (length(s) > 160) { s = substr(s, 1, 157); sub(/[[:space:]]+[^[:space:]]*$/, "", s); s = s "..." }
			sub(/:$/, "", s)
			print s }'
}

slug() {
	s=${1%.md}
	case "$s" in
	GETTING_STARTED) echo getting-started/single-host; return ;;
	README) return ;;
	index) return ;;
	*/index) s=${s%/index} ;;
	esac
	echo "$s" | tr 'A-Z_' 'a-z-'
}

section() {
	case "$1" in
	*/*) d=${1%%/*}; printf '%s' "$d" | awk '{ print toupper(substr($0, 1, 1)) substr($0, 2) }' | tr '-' ' ' ;;
	*) printf 'Overview' ;;
	esac
}

files=$(cd "$docs" && find . -name '*.md' | sed 's|^\./||' | awk '
	{ k = index($0, "/") ? "1" : "0"; print k "\t" $0 }' | sort | cut -f2-)

{
	echo "# Hob"
	echo
	echo "> Hob is a self-hosted AI team that runs on your own hardware. These guides cover installation, configuration, operation, features and security of the lobslaw node that powers it."
	echo
	echo "The full text of every guide is available in [llms-full.txt]($site/llms-full.txt)."
	last=
	for f in $files; do
		sec=$(section "$f")
		if [ "$sec" != "$last" ]; then
			printf '\n## %s\n\n' "$sec"
			last=$sec
		fi
		s=$(slug "$f")
		url="$base/"
		[ -z "$s" ] || url="$base/$s/"
		line="- [$(title "$docs/$f")]($url)"
		d=$(summary "$docs/$f")
		[ -z "$d" ] || line="$line: $d"
		echo "$line"
	done
} >"$out/llms.txt"

{
	echo "# Hob user documentation"
	echo
	echo "> Full text of the Hob guides, one section per file, in path order."
	for f in $files; do
		printf '\n---\n\n<!-- source: docs/user/%s -->\n\n' "$f"
		body "$docs/$f"
	done
} >"$out/llms-full.txt"
