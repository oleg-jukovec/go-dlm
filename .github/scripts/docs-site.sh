#!/usr/bin/env bash
# The docs site: the package page of the toolchain's own
# documentation server, the pkg.go.dev front end itself, frozen to
# static files. The server reads a throwaway copy of the sources
# with the test build constraints dropped: it only parses them, and
# its file matcher knows no custom build tags, so the tagged example
# tests stay invisible otherwise. The published page has no server
# behind it: its package routes go to the real pkg.go.dev and its
# source links to the GitHub tree, DOCS_REF picking the tree.
set -euo pipefail

root=$(pwd)
module=$(sed -n 's/^module \(\S*\).*/\1/p' go.mod)
repo=https://$(cut -d/ -f1-3 <<<"$module")
ref=${DOCS_REF:-master}
short=${ref:0:7}
out=$root/docs

tmp=$(mktemp -d)
killserver=''
trap '[[ -n $killserver ]] && kill $killserver 2>/dev/null; rm -rf "$tmp"' EXIT

tar --exclude=./docs --exclude=./.git -C "$root" -cf - . | tar -C "$tmp" -xf -
find "$tmp" -name '*_test.go' -exec sed -i '/^\/\/go:build /d; /^\/\/ +build /d' {} +

cd "$tmp"
go doc -http . >"$tmp/doc.log" 2>&1 &
killserver=$!

url=''
for _ in $(seq 1 120); do
  url=$(sed -n 's|.*\(http://localhost:[0-9]*\).*|\1|p' "$tmp/doc.log" | head -1)
  [[ -n $url ]] && break
  sleep 0.5
done
[[ -n $url ]] || { cat "$tmp/doc.log" >&2; exit 1; }

# One page holds the whole package: its README, index, examples.
mkdir -p "$out"
curl -fsSL "$url/pkg/$module" -o "$out/index.html"

# Assets: everything the page pulls, then everything the stylesheets
# pull in turn. The page loads its scripts by name from inline
# snippets, so quotes, not just src attributes, mark the targets.
pull() {
  local a
  for a in $(grep -oE "['\"]/(static|third_party)/[^'\"]+" "$1" | sed "s/^['\"]//; s/\?.*//"); do
    mkdir -p "$out$(dirname "$a")"
    curl -fsSL "$url$a" -o "$out$a"
  done
}
pull "$out/index.html"
# The stylesheets' url() targets, resolved against each stylesheet:
# the ones the local server does not answer, /images/ among them,
# come from the real pkg.go.dev, which does.
find "$out/static" "$out/third_party" -name '*.css' 2>/dev/null | while read -r f; do
  css_assets() {
    grep -oE 'url\([^)]+\)' "$f" | sed -E 's/^url\(["'\'']?//; s/["'\'']?\)$//' \
      | grep -vE '^(data:|#|https?:|//)' | sed 's/?.*//; s/#.*//'
  }
  while read -r a; do
    if [[ $a == /* ]]; then
      target=${a#/}
    else
      target=$(realpath -m --relative-to="$out" "$(dirname "$f")/$a")
    fi
    if [[ ! -f $out/$target ]]; then
      mkdir -p "$out$(dirname "$target")"
      curl -fsSL "$url/$target" -o "$out/$target" 2>/dev/null ||
        curl -fsSL "https://pkg.go.dev/$target" -o "$out/$target" 2>/dev/null || rm -f "$out/$target"
    fi
  done < <(css_assets)
done

# The server answers for no one: its source browsing points at the
# GitHub tree of the built commit, its package routes and forms at
# pkg.go.dev, and its own module links at the page itself. /static/
# and /third_party/ park aside behind placeholders while the routes
# move, then come back page-relative: the published site lives
# under a subpath, where domain-absolute references fall off the
# domain root.
sed -i -E \
  -e 's|"/static/|"@static@/|g' \
  -e 's|"/third_party/|"@thirdparty@/|g' \
  -e "s|'/static/|'static/|g" \
  -e "s|'/third_party/|'thirdparty/|g" \
  -e "s|href=\"/files$tmp/$module/([^\"]*)\"|href=\"$repo/blob/$ref/\1\"|g" \
  -e "s|href=\"/$module[^\"]*\"|href=\"index.html\"|g" \
  -e 's|href="/([a-z][a-z0-9_]*)|href="https://pkg.go.dev/\1|g' \
  -e 's|href="/"|href="https://pkg.go.dev/"|g' \
  -e 's|action="/|action="https://pkg.go.dev/|g' \
  -e 's|@v0\.0\.0|@'"$short"'|g' \
  -e 's|"v0\.0\.0"|"'"$short"'"|g' \
  -e 's|@static@|static|g' \
  -e 's|@thirdparty@|third_party|g' \
  "$out/index.html"

# The stylesheets pull fonts and images by domain-absolute url()
# too: the ones fetched climb out of the stylesheet's directory to
# reach them, the ones no one serves (legacy go.dev /images/ paths,
# dead even on pkg.go.dev itself) point at pkg.go.dev and keep the
# fallback chains their authors wrote.
find "$out/static" "$out/third_party" -name '*.css' 2>/dev/null | while read -r f; do
  up=''; p=$(dirname "${f#"$out"/}")
  while [[ $p != . ]]; do up=$up../; p=$(dirname "$p"); done
  while read -r t; do
    if [[ -f $out/${t#/} ]]; then
      sed -i "s|url(/$t|url($up$t|g" "$f"
    else
      sed -i "s|url(/$t|url(https://pkg.go.dev/$t|g" "$f"
    fi
  done < <(grep -oE 'url\(/[^(*)"]+' "$f" | sed 's|url(/||' | sort -u)
done

# Nothing may keep calling the server that is already gone.
if left=$(grep -oE '(href|src|action)="/[^"]*"' "$out/index.html"); then
  echo 'docs-site: links without a target remain:' >&2
  echo "$left" >&2
  exit 1
fi
miss=$(grep -oE "['\"](static|third_party)/[^'\"]+" "$out/index.html" \
  | sed "s/^['\"]//; s/\?.*//" | sort -u | while read -r a; do
      [[ -f $out/$a ]] || echo "$a"
    done)
[[ -z $miss ]] || { echo 'docs-site: assets not pulled:' >&2; echo "$miss" >&2; exit 1; }
cssmiss=$(find "$out/static" "$out/third_party" -name '*.css' 2>/dev/null | while read -r f; do
  grep -oE 'url\([^)]+\)' "$f" | sed -E 's/^url\(["'\'']?//; s/["'\'']?\)$//' \
    | grep -vE '^(data:|#|https?:|//)' | sed 's/?.*//; s/#.*//' | while read -r a; do
        [[ -f "$(dirname "$f")/$a" ]] || echo "$f: $a"
      done
done)
[[ -z $cssmiss ]] || { echo 'docs-site: css assets not pulled:' >&2; echo "$cssmiss" >&2; exit 1; }
