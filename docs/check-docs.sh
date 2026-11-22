#!/bin/sh
# docs/check-docs.sh: the docs gate. Run it after every docs refresh:
#
#     sh docs/check-docs.sh
#
# The site is bilingual. docs/site/index.html is a small language chooser; the
# pages live in docs/site/en/ and docs/site/ko/ and share docs/site/assets/.
# The contributor Markdown is CONTRIBUTING.md and docs/dev/*.md (English) with
# CONTRIBUTING.ko.md and docs/dev/ko/*.md (Korean). The script checks the site
# pages, the Markdown and their mirror relationship, and prints one line per
# problem as "docs check: <file>: <problem>". It exits 1 when there is any
# problem and prints "docs check: OK" otherwise.
#
# POSIX sh and portable tool flags only (the maintainer's host may be macOS):
# no sed -i, no GNU long options, no awk interval braces. Files that do not
# exist yet are skipped, so the script also works on a half-written docs tree.
# A language directory that does not exist yet is skipped, and links into it
# are not checked until it exists.
#
# Checks:
#   1  every relative href/src in site pages resolves against the page's own
#      directory, including #fragments
#   2  relative Markdown link targets exist
#   3  no external resource, no script element, no remote CSS url() or @import
#   4  every page has a viewport meta, a title and links its stylesheet (the
#      root page assets/style.css, language pages ../assets/style.css); a
#      language page has <html lang> matching its directory; every h2 and h3
#      has an id; no other page sits at the site root
#   5  per language, the site nav block is identical on every page (aria-current
#      aside) and links every page of that language
#   6  mirror parity per language: CONTRIBUTING[.ko].md <-> contributing.html
#      and docs/dev/[ko/]<x>.md <-> dev-<x>.html exist together and have
#      identical h1-h3 headings in identical order
#   7  every MW_ name used in the docs appears in the code
#   8  no Go source files under docs/

set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
cd "$root"

tmp=$(mktemp -d "${TMPDIR:-/tmp}/check-docs.XXXXXX")
trap 'rm -rf "${tmp:?}"' EXIT INT TERM
: > "$tmp/problems"

# note FILE MESSAGE: record and print one problem.
note() {
	printf 'docs check: %s: %s\n' "$1" "$2" | tee -a "$tmp/problems"
}

site=docs/site
langs=""
for l in en ko; do
	[ -d "$site/$l" ] && langs="$langs $l"
done
pages=""
[ -e "$site/index.html" ] && pages="$site/index.html"
for l in $langs; do
	for f in "$site/$l"/*.html; do
		[ -e "$f" ] && pages="$pages $f"
	done
done
for f in "$site"/*.html; do
	[ -e "$f" ] || continue
	[ "$f" = "$site/index.html" ] || note "$f" "unexpected page at the site root (pages live in docs/site/<lang>/)"
done
mds=""
for f in CONTRIBUTING.md CONTRIBUTING.ko.md docs/dev/*.md docs/dev/ko/*.md; do
	[ -e "$f" ] && mds="$mds $f"
done

# ---- 1. links and fragments in site pages ---------------------------------
for page in $pages; do
	pagedir=$(dirname "$page")
	grep -o -E '(href|src)="[^"]*"' "$page" 2>/dev/null | sed -E 's/^(href|src)="//; s/"$//' | sort -u > "$tmp/links" || true
	while IFS= read -r link; do
		case "$link" in
			"" | http://* | https://* | mailto:*) continue ;;
		esac
		case "$link" in
			"#"*)
				target=$page
				frag=${link#\#}
				;;
			*)
				path=${link%%#*}
				# Leniency: skip links into a language tree that does not exist yet.
				case "$path" in
					../en/* | en/*) [ -d "$site/en" ] || continue ;;
					../ko/* | ko/*) [ -d "$site/ko" ] || continue ;;
				esac
				target=$pagedir/$path
				case "$link" in
					*"#"*) frag=${link#*#} ;;
					*) frag="" ;;
				esac
				;;
		esac
		if [ ! -e "$target" ]; then
			note "$page" "link target does not exist: $link"
			continue
		fi
		if [ -n "$frag" ]; then
			if ! grep -q -F "id=\"$frag\"" "$target"; then
				note "$page" "fragment has no matching id in the target page: $link"
			fi
		fi
	done < "$tmp/links"
done

# ---- 2. relative Markdown links -------------------------------------------
for md in $mds; do
	dir=$(dirname "$md")
	grep -o -E '\]\([^)]*\)' "$md" 2>/dev/null | sed -E 's/^\]\(//; s/\)$//' | sort -u > "$tmp/mdlinks" || true
	while IFS= read -r link; do
		case "$link" in
			"" | http://* | https://* | mailto:* | "#"*) continue ;;
		esac
		path=${link%%#*}
		if [ ! -e "$dir/$path" ]; then
			note "$md" "link target does not exist: $link"
		fi
	done < "$tmp/mdlinks"
done

# ---- 3. no external resources, no scripts ---------------------------------
for page in $pages; do
	if grep -q -E '<script' "$page"; then
		note "$page" "contains a script element (the site must work without JavaScript)"
	fi
	if grep -q -E '<link[^>]*href="(https?:)?//' "$page"; then
		note "$page" "loads an external stylesheet or link resource"
	fi
	if grep -q -E '(src|srcset|poster|data)="(https?:)?//' "$page"; then
		note "$page" "loads an external resource through src, srcset, poster or data"
	fi
	if grep -q -E 'url\([^)]*(https?:)?//' "$page"; then
		note "$page" "has a remote url() in inline style"
	fi
done
for css in "$site"/assets/*.css; do
	[ -e "$css" ] || continue
	if grep -q -E '@import|url\([ "'"'"']*(https?:)?//' "$css"; then
		note "$css" "has an @import or a remote url()"
	fi
done

# ---- 4. page basics, language attribute and heading ids -------------------
for page in $pages; do
	grep -q -E '<meta name="viewport"' "$page" || note "$page" "missing viewport meta tag"
	grep -q -E '<title>[^<]+</title>' "$page" || note "$page" "missing or empty title"
	if [ "$page" = "$site/index.html" ]; then
		grep -q -F 'href="assets/style.css"' "$page" || note "$page" "does not link assets/style.css"
	else
		lang=$(basename "$(dirname "$page")")
		grep -q -F 'href="../assets/style.css"' "$page" || note "$page" "does not link ../assets/style.css"
		grep -q -F "<html lang=\"$lang\">" "$page" || note "$page" "html lang attribute does not match its directory ($lang)"
	fi
	grep -E '<h[23]([ >]|$)' "$page" | grep -v -E '<h[23][^>]* id="[^"]+"' > "$tmp/noid" || true
	if [ -s "$tmp/noid" ]; then
		note "$page" "h2 or h3 without an id: $(head -n 1 "$tmp/noid" | sed -E 's/^[[:space:]]+//' | cut -c1-80)"
	fi
done

# ---- 5. nav consistency, per language -------------------------------------
for lang in $langs; do
	first_sum=""
	first_page=""
	for page in "$site/$lang"/*.html; do
		[ -e "$page" ] || continue
		sed -n '/<nav class="site-nav"/,/<\/nav>/p' "$page" | sed 's/ aria-current="page"//' > "$tmp/nav.cur"
		if [ ! -s "$tmp/nav.cur" ]; then
			note "$page" 'has no <nav class="site-nav"> block'
			continue
		fi
		sum=$(cksum < "$tmp/nav.cur")
		if [ -z "$first_sum" ]; then
			first_sum=$sum
			first_page=$page
			cp "$tmp/nav.cur" "$tmp/nav.first"
		elif [ "$sum" != "$first_sum" ]; then
			note "$page" "nav block differs from $first_page (only aria-current may differ)"
			diff "$tmp/nav.first" "$tmp/nav.cur" | head -n 8 | sed 's/^/docs check:   /' || true
		fi
	done
	if [ -n "$first_page" ]; then
		for page in "$site/$lang"/*.html; do
			[ -e "$page" ] || continue
			base=$(basename "$page")
			if ! grep -q -F "href=\"$base\"" "$tmp/nav.first"; then
				note "$first_page" "nav does not link $base"
			fi
		done
	fi
done

# ---- 6. mirror parity -----------------------------------------------------
md_headings() {
	awk '
		/^```/ { fence = !fence; next }
		fence { next }
		/^#+[ \t]/ {
			match($0, /^#+/)
			n = RLENGTH
			if (n <= 3) {
				t = substr($0, n + 2)
				gsub(/`/, "", t)
				sub(/^[ \t]+/, "", t)
				sub(/[ \t]+$/, "", t)
				print n "\t" t
			}
		}
	' "$1"
}

html_headings() {
	awk '
		{
			line = $0
			while (match(line, /<h[123][ >]/)) {
				n = substr(line, RSTART + 2, 1)
				rest = substr(line, RSTART)
				sub(/^<h[123][^>]*>/, "", rest)
				sub(/<\/h[123]>.*$/, "", rest)
				gsub(/<[^>]*>/, "", rest)
				gsub(/&lt;/, "<", rest)
				gsub(/&gt;/, ">", rest)
				gsub(/&quot;/, "\"", rest)
				gsub(/&#39;/, "'"'"'", rest)
				gsub(/&amp;/, "\\&", rest)
				sub(/^[ \t]+/, "", rest)
				sub(/[ \t]+$/, "", rest)
				print n "\t" rest
				line = substr(line, RSTART + RLENGTH)
			}
		}
	' "$1"
}

compare_pair() {
	md=$1
	html=$2
	if [ -e "$md" ] && [ ! -e "$html" ]; then
		note "$md" "has no site mirror $html"
		return
	fi
	if [ ! -e "$md" ] && [ -e "$html" ]; then
		note "$html" "has no Markdown source $md"
		return
	fi
	[ -e "$md" ] || return 0
	md_headings "$md" > "$tmp/h.md"
	html_headings "$html" > "$tmp/h.html"
	if ! cmp -s "$tmp/h.md" "$tmp/h.html"; then
		note "$html" "h1-h3 headings differ from $md (Markdown is the source; mirror it)"
		diff "$tmp/h.md" "$tmp/h.html" | head -n 12 | sed 's/^/docs check:   /' || true
	fi
}

# mirror_lang LANG CONTRIBUTING-MD DEVDIR: pair one language's Markdown with its site pages.
mirror_lang() {
	lang=$1
	contrib=$2
	devdir=$3
	[ -d "$site/$lang" ] || return 0
	compare_pair "$contrib" "$site/$lang/contributing.html"
	for md in "$devdir"/*.md; do
		[ -e "$md" ] || continue
		name=$(basename "$md" .md)
		compare_pair "$md" "$site/$lang/dev-$name.html"
	done
	for html in "$site/$lang"/dev-*.html; do
		[ -e "$html" ] || continue
		name=$(basename "$html" .html)
		name=${name#dev-}
		[ -e "$devdir/$name.md" ] || note "$html" "has no Markdown source $devdir/$name.md"
	done
	return 0
}

mirror_lang en CONTRIBUTING.md docs/dev
mirror_lang ko CONTRIBUTING.ko.md docs/dev/ko

# ---- 7. MW_ names exist in the code ---------------------------------------
if [ -n "$pages$mds" ]; then
	# shellcheck disable=SC2086
	grep -h -o -E 'MW_[A-Z0-9_]+' $pages $mds 2>/dev/null | sort -u > "$tmp/mwnames" || true
	while IFS= read -r name; do
		[ -n "$name" ] || continue
		if ! grep -R -q -w -F -- "$name" cmd internal pkg test tools Makefile 2>/dev/null; then
			note "docs" "$name is documented but appears nowhere in cmd internal pkg test tools Makefile"
		fi
	done < "$tmp/mwnames"
fi

# ---- 8. no Go source under docs/ ------------------------------------------
find docs -name '*.go' > "$tmp/gofiles"
if [ -s "$tmp/gofiles" ]; then
	while IFS= read -r f; do
		note "$f" "Go source under docs/ would join the module and go test ./..."
	done < "$tmp/gofiles"
fi

if [ -s "$tmp/problems" ]; then
	exit 1
fi
echo "docs check: OK"
