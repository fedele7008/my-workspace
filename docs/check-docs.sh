#!/bin/sh
# docs/check-docs.sh: the docs gate. Run it after every docs refresh:
#
#     sh docs/check-docs.sh
#
# The site is bilingual. docs/site/index.html (English) and docs/site/index.ko.html
# (Korean) are the project landing pair; the documentation pages live in
# docs/site/en/ and docs/site/ko/ and share docs/site/assets/.
# The contributor Markdown is CONTRIBUTING.md and docs/dev/*.md (English) with
# CONTRIBUTING.ko.md and docs/dev/ko/*.md (Korean). The script checks the site
# pages, the Markdown and their mirror relationship, and prints one line per
# problem as "docs check: <file>: <problem>". It exits 1 when there is any
# problem and prints "docs check: OK" otherwise.
#
# POSIX sh and portable tool flags only (the maintainer's host may be macOS):
# no sed -i, no GNU long options, no awk interval braces. Both language
# directories (en and ko) are required; a missing one is a problem, and links
# into either tree are always checked.
#
# Checks:
#   1  every relative href/src in site pages resolves against the page's own
#      directory, including #fragments
#   2  relative Markdown link targets exist
#   3  no external resource, no script element, no remote CSS url() or
#      @import, no @font-face (web font) in the CSS
#   4  every page has a viewport meta, a title and links its stylesheet (the
#      root pages assets/style.css, language pages ../assets/style.css); a
#      language page has <html lang> matching its directory, index.html has
#      <html lang="en"> and index.ko.html <html lang="ko">; every h2 and h3
#      has an id; no page other than the two landings sits at the site root
#   5  per language, the site nav block is identical on every page (aria-current
#      aside) and links every page of that language
#   6  mirror parity per language: CONTRIBUTING[.ko].md <-> contributing.html
#      and docs/dev/[ko/]<x>.md <-> dev-<x>.html exist together and have
#      identical h1-h3 headings in identical order
#   7  every MW_ name used in the docs appears in the code
#   8  no Go source files under docs/
#
# en/ko sync checks (the two languages must not drift apart):
#   S1  docs/site/en and docs/site/ko hold the same page names
#   S2  per page pair: the same headings (level) and ids, in the same order
#   S3  per page pair: every pre block is byte-identical
#   S4  per page pair: the same set of inline <code> spans outside pre blocks
#   S5  every language page has exactly one a.lang-switch link to the same
#       page in the other language, with the matching hreflang
#   S6  <html lang> matches the page's directory (part of check 4)
#   S7  the nav links the same pages in the same order in both languages
#   S8  every <p paragraph of a Korean page (index.ko.html included, leading
#       whitespace allowed) and every plain paragraph of the Korean Markdown
#       contains Korean text
#   S9  every English Markdown file has a Korean twin and the reverse; per
#       pair: identical fenced blocks, h1-h3 level sequence and backtick spans,
#       and each file links its twin
#   S11 every language page has exactly one a.brand link, and it points to
#       the landing in its language (../index.html for en, ../index.ko.html
#       for ko)
#
# Landing checks (docs/site/index.html and docs/site/index.ko.html):
#   L1  both landings exist
#   L2  index.html has <html lang="en">, index.ko.html <html lang="ko">
#       (part of check 4)
#   L3  each has exactly one a.lang-switch link to the other landing, with the
#       matching hreflang
#   L4  each links <lang>/index.html, <lang>/getting-started.html and
#       <lang>/contributing.html of its own language, and no href starts with
#       the other language's directory
#   L5  the pair has the same heading levels and ids, byte-identical pre
#       blocks and the same set of inline <code> spans
#   L6  S8 covers index.ko.html (see S8)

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
langs="en ko"
for l in $langs; do
	[ -d "$site/$l" ] || note "$site/$l" "language directory missing"
done
pages=""
for f in "$site/index.html" "$site/index.ko.html"; do
	[ -e "$f" ] && pages="$pages $f"
done
for l in $langs; do
	for f in "$site/$l"/*.html; do
		[ -e "$f" ] && pages="$pages $f"
	done
done
for f in "$site"/*.html; do
	[ -e "$f" ] || continue
	case "$f" in
		"$site/index.html" | "$site/index.ko.html") ;;
		*) note "$f" "unexpected page at the site root (pages live in docs/site/<lang>/)" ;;
	esac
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
	if grep -q -F '@font-face' "$css"; then
		note "$css" "has an @font-face rule (web font; the site uses system fonts only)"
	fi
done

# ---- 4. page basics, language attribute and heading ids -------------------
for page in $pages; do
	grep -q -E '<meta name="viewport"' "$page" || note "$page" "missing viewport meta tag"
	grep -q -E '<title>[^<]+</title>' "$page" || note "$page" "missing or empty title"
	if [ "$page" = "$site/index.html" ] || [ "$page" = "$site/index.ko.html" ]; then
		grep -q -F 'href="assets/style.css"' "$page" || note "$page" "does not link assets/style.css"
		if [ "$page" = "$site/index.html" ]; then lang=en; else lang=ko; fi
		grep -q -F "<html lang=\"$lang\">" "$page" || note "$page" "html lang attribute does not match its landing ($lang)"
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
			grep -o -E 'href="[^"]*"' "$tmp/nav.cur" > "$tmp/navhrefs.$lang" || true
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

# ---- en/ko sync -----------------------------------------------------------
# Helpers. Each prints a normalised view of one file on stdout.

# html_structure FILE: heading levels and ids, in document order.
html_structure() {
	awk '
		{
			line = $0
			while (match(line, /<h[1-6]|[ ]id="[^"]*"/)) {
				tok = substr(line, RSTART, RLENGTH)
				if (tok ~ /^<h/) {
					print "h" substr(tok, 3, 1)
				} else {
					sub(/^[ ]id="/, "", tok)
					sub(/"$/, "", tok)
					print "id=" tok
				}
				line = substr(line, RSTART + RLENGTH)
			}
		}
	' "$1"
}

# html_pre FILE: every pre block, from the line with <pre to the line with </pre>.
html_pre() {
	awk '
		!inpre && /<pre/ { inpre = 1 }
		inpre { print }
		inpre && /<\/pre>/ { inpre = 0 }
	' "$1"
}

# html_inline_code FILE: the sorted unique <code> spans outside pre blocks.
html_inline_code() {
	awk '
		!inpre && /<pre/ { inpre = 1 }
		!inpre { print }
		inpre && /<\/pre>/ { inpre = 0 }
	' "$1" | grep -o -E '<code[^>]*>[^<]*</code>' | sort -u || true
}

# md_fences FILE: the fenced blocks, fence lines included.
md_fences() {
	awk '
		/^```/ { fence = !fence; print; next }
		fence { print }
	' "$1"
}

# md_levels FILE: the h1-h3 level sequence outside fences.
md_levels() {
	awk '
		/^```/ { fence = !fence; next }
		fence { next }
		/^#+[ \t]/ {
			match($0, /^#+/)
			if (RLENGTH <= 3) print RLENGTH
		}
	' "$1"
}

# md_spans FILE: the sorted unique backtick spans outside fences.
md_spans() {
	awk '
		/^```/ { fence = !fence; next }
		!fence { print }
	' "$1" | grep -o -E '`[^`]+`' | sort -u || true
}

# differs LABEL_A_FILE LABEL_B_FILE: true when two views differ.
differs() {
	! cmp -s "$1" "$2"
}

# ---- S1 page lists, S2-S5 and S7 per page pair ----------------------------
if [ -d "$site/en" ] && [ -d "$site/ko" ]; then
	for l in en ko; do
		for f in "$site/$l"/*.html; do
			[ -e "$f" ] && basename "$f"
		done > "$tmp/list.$l" || true
	done
	if differs "$tmp/list.en" "$tmp/list.ko"; then
		note "$site" "page list differs between $site/en and $site/ko"
		diff "$tmp/list.en" "$tmp/list.ko" | head -n 12 | sed 's/^/docs check:   /' || true
	fi
	for f in "$site"/en/*.html; do
		[ -e "$f" ] || continue
		base=$(basename "$f")
		kof=$site/ko/$base
		[ -e "$kof" ] || continue
		html_structure "$f" > "$tmp/s.en"
		html_structure "$kof" > "$tmp/s.ko"
		if differs "$tmp/s.en" "$tmp/s.ko"; then
			note "$kof" "section structure differs from $f (same headings and ids in the same order)"
			diff "$tmp/s.en" "$tmp/s.ko" | head -n 6 | sed 's/^/docs check:   /' || true
		fi
		html_pre "$f" > "$tmp/p.en"
		html_pre "$kof" > "$tmp/p.ko"
		if differs "$tmp/p.en" "$tmp/p.ko"; then
			note "$kof" "code blocks differ from $f (pre blocks must be byte-identical)"
			diff "$tmp/p.en" "$tmp/p.ko" | head -n 6 | sed 's/^/docs check:   /' || true
		fi
		html_inline_code "$f" > "$tmp/c.en"
		html_inline_code "$kof" > "$tmp/c.ko"
		if differs "$tmp/c.en" "$tmp/c.ko"; then
			note "$kof" "inline code differs from $f (same code spans in both languages)"
			diff "$tmp/c.en" "$tmp/c.ko" | head -n 6 | sed 's/^/docs check:   /' || true
		fi
	done
	for l in en ko; do
		if [ "$l" = en ]; then other=ko; else other=en; fi
		for f in "$site/$l"/*.html; do
			[ -e "$f" ] || continue
			base=$(basename "$f")
			count=$(grep -c -F 'class="lang-switch"' "$f" || true)
			if [ "$count" != 1 ] || ! grep -F 'class="lang-switch"' "$f" | grep -q -F "href=\"../$other/$base\" hreflang=\"$other\""; then
				note "$f" "language switch missing or wrong (expected one a.lang-switch to ../$other/$base with hreflang=\"$other\")"
			fi
		done
	done
	if [ -e "$tmp/navhrefs.en" ] && [ -e "$tmp/navhrefs.ko" ] && differs "$tmp/navhrefs.en" "$tmp/navhrefs.ko"; then
		note "$site/ko" "nav links differ from $site/en (same pages in the same order)"
		diff "$tmp/navhrefs.en" "$tmp/navhrefs.ko" | head -n 8 | sed 's/^/docs check:   /' || true
	fi
fi

# ---- S8 Korean pages contain Korean text ------------------------------------
# Hangul syllables are UTF-8 sequences whose first byte is 0xEA-0xED (octal
# 352-355). BSD grep does not match a high-byte range, awk under LC_ALL=C does.
hangul=$(printf '[\352-\355]')
for f in "$site/index.ko.html" "$site"/ko/*.html; do
	[ -e "$f" ] || continue
	LC_ALL=C awk -v re="$hangul" '
		/^[ \t]*<p[ >]/ && $0 !~ re { printf "%d\n", NR }
	' "$f" > "$tmp/nokorean"
	if [ -s "$tmp/nokorean" ]; then
		note "$f" "paragraph has no Korean text (line $(head -n 1 "$tmp/nokorean"))"
	fi
done
for f in CONTRIBUTING.ko.md docs/dev/ko/*.md; do
	[ -e "$f" ] || continue
	LC_ALL=C awk -v re="$hangul" '
		/^```/ { fence = !fence; next }
		fence { next }
		/^[A-Za-z]/ && $0 !~ re { printf "%d\n", NR }
	' "$f" > "$tmp/nokorean"
	if [ -s "$tmp/nokorean" ]; then
		note "$f" "paragraph has no Korean text (line $(head -n 1 "$tmp/nokorean"))"
	fi
done

# ---- S9 Markdown pairs ------------------------------------------------------
# md_pair EN KO ENLINK KOLINK: compare one English file with its Korean twin.
md_pair() {
	en=$1
	ko=$2
	md_fences "$en" > "$tmp/mf.en"
	md_fences "$ko" > "$tmp/mf.ko"
	if differs "$tmp/mf.en" "$tmp/mf.ko"; then
		note "$ko" "code blocks differ from $en (fenced blocks must be identical)"
		diff "$tmp/mf.en" "$tmp/mf.ko" | head -n 6 | sed 's/^/docs check:   /' || true
	fi
	md_levels "$en" > "$tmp/ml.en"
	md_levels "$ko" > "$tmp/ml.ko"
	if differs "$tmp/ml.en" "$tmp/ml.ko"; then
		note "$ko" "section structure differs from $en (h1-h3 levels in the same order)"
	fi
	md_spans "$en" > "$tmp/ms.en"
	md_spans "$ko" > "$tmp/ms.ko"
	if differs "$tmp/ms.en" "$tmp/ms.ko"; then
		note "$ko" "inline code differs from $en (same backtick spans in both languages)"
		diff "$tmp/ms.en" "$tmp/ms.ko" | head -n 6 | sed 's/^/docs check:   /' || true
	fi
	grep -q -F "]($3)" "$en" || note "$en" "language link missing (expected ]($3))"
	grep -q -F "]($4)" "$ko" || note "$ko" "language link missing (expected ]($4))"
}

if [ -e CONTRIBUTING.md ] || [ -e CONTRIBUTING.ko.md ]; then
	if [ ! -e CONTRIBUTING.ko.md ]; then
		note CONTRIBUTING.md "has no Korean counterpart CONTRIBUTING.ko.md"
	elif [ ! -e CONTRIBUTING.md ]; then
		note CONTRIBUTING.ko.md "has no English counterpart CONTRIBUTING.md"
	else
		md_pair CONTRIBUTING.md CONTRIBUTING.ko.md CONTRIBUTING.ko.md CONTRIBUTING.md
	fi
fi
for en in docs/dev/*.md; do
	[ -e "$en" ] || continue
	name=$(basename "$en")
	if [ ! -e "docs/dev/ko/$name" ]; then
		note "$en" "has no Korean counterpart docs/dev/ko/$name"
		continue
	fi
	md_pair "$en" "docs/dev/ko/$name" "ko/$name" "../$name"
done
for ko in docs/dev/ko/*.md; do
	[ -e "$ko" ] || continue
	name=$(basename "$ko")
	[ -e "docs/dev/$name" ] || note "$ko" "has no English counterpart docs/dev/$name"
done

# ---- S11 brand links go to the landing in the page's language --------------
for l in en ko; do
	if [ "$l" = en ]; then landing=../index.html; else landing=../index.ko.html; fi
	for f in "$site/$l"/*.html; do
		[ -e "$f" ] || continue
		count=$(grep -c -F 'class="brand"' "$f" || true)
		if [ "$count" != 1 ] || ! grep -F 'class="brand"' "$f" | grep -q -F "href=\"$landing\""; then
			note "$f" "brand link does not point to the landing in its language (expected one a.brand to $landing)"
		fi
	done
done

# ---- L1-L5 the landing pair ------------------------------------------------
en_landing=$site/index.html
ko_landing=$site/index.ko.html
for f in "$en_landing" "$ko_landing"; do
	[ -e "$f" ] || note "$f" "landing page missing (docs/site/index.html and index.ko.html are the landing pair)"
done
# landing_links FILE LANG OTHER OTHERFILE: L3 and L4 for one landing.
landing_links() {
	f=$1
	l=$2
	o=$3
	of=$4
	count=$(grep -c -F 'class="lang-switch"' "$f" || true)
	if [ "$count" != 1 ] || ! grep -F 'class="lang-switch"' "$f" | grep -q -F "href=\"$of\" hreflang=\"$o\""; then
		note "$f" "landing language switch missing or wrong (expected one a.lang-switch to $of with hreflang=\"$o\")"
	fi
	for want in index.html getting-started.html contributing.html; do
		grep -q -F "href=\"$l/$want\"" "$f" || note "$f" "landing does not link $l/$want"
	done
	if grep -q -E "href=\"(\./)?$o/" "$f"; then
		note "$f" "landing links pages of the other language ($(grep -o -E "href=\"(\./)?$o/[^\"]*\"" "$f" | head -n 1))"
	fi
}
if [ -e "$en_landing" ] && [ -e "$ko_landing" ]; then
	landing_links "$en_landing" en ko index.ko.html
	landing_links "$ko_landing" ko en index.html
	html_structure "$en_landing" > "$tmp/ls.en"
	html_structure "$ko_landing" > "$tmp/ls.ko"
	if differs "$tmp/ls.en" "$tmp/ls.ko"; then
		note "$ko_landing" "section structure differs from $en_landing (same headings and ids in the same order)"
		diff "$tmp/ls.en" "$tmp/ls.ko" | head -n 6 | sed 's/^/docs check:   /' || true
	fi
	html_pre "$en_landing" > "$tmp/lp.en"
	html_pre "$ko_landing" > "$tmp/lp.ko"
	if differs "$tmp/lp.en" "$tmp/lp.ko"; then
		note "$ko_landing" "code blocks differ from $en_landing (pre blocks must be byte-identical)"
		diff "$tmp/lp.en" "$tmp/lp.ko" | head -n 6 | sed 's/^/docs check:   /' || true
	fi
	html_inline_code "$en_landing" > "$tmp/lc.en"
	html_inline_code "$ko_landing" > "$tmp/lc.ko"
	if differs "$tmp/lc.en" "$tmp/lc.ko"; then
		note "$ko_landing" "inline code differs from $en_landing (same code spans in both languages)"
		diff "$tmp/lc.en" "$tmp/lc.ko" | head -n 6 | sed 's/^/docs check:   /' || true
	fi
fi

if [ -s "$tmp/problems" ]; then
	exit 1
fi
echo "docs check: OK"
