#!/bin/sh
# Cut a release: choose the version, write CHANGELOG.md, commit and tag
# vX.Y.Z, then ask before pushing. Pushing the tag starts release.yml, which
# publishes; until then everything is local and can be undone.
#
# Run it from a terminal, on main as it is on origin. It takes no
# arguments: the version is chosen from a menu, never guessed. Needs
# git-cliff, and GITHUB_TOKEN so that the changelog links pull requests
# and contributors (without it, entries link commits).
set -eu

die() { echo "release: $*" >&2; exit 1; }
ask() { printf '%s' "$1"; read -r REPLY || { echo; die "no answer"; }; }

[ "$#" -eq 0 ] || die "takes no arguments; the version is chosen from a menu"
[ -t 0 ] && [ -t 1 ] || die "run it from a terminal"
command -v git-cliff >/dev/null || die "git-cliff is not installed (https://git-cliff.org/docs/installation)"
cd "$(git rev-parse --show-toplevel)"
[ "$(git branch --show-current)" = main ] || die "not on main"
[ -z "$(git status --porcelain)" ] || die "the working tree is not clean"
git fetch -q origin main || die "could not fetch origin/main"
[ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] || die "main is not origin/main: pull or push first"
[ -n "${GITHUB_TOKEN:-}" ] || echo "release: GITHUB_TOKEN is not set; the changelog will link commits, not pull requests"

last=$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || echo v0.0.0)
suggested=$(git-cliff --offline --bumped-version 2>/dev/null) || die "git-cliff could not work out the next version"
[ "$suggested" != "$last" ] || die "nothing to release since $last"

# Before 1.0 nothing is promised: a breaking change or a feature bumps the
# minor, a fix the patch (cliff.toml's [bump]). 1.0.0 has to be chosen.
IFS=. read -r major minor patch <<V
${last#v}
V
choices=$suggested
for v in "v$major.$minor.$((patch + 1))" "v$major.$((minor + 1)).0" v1.0.0; do
  case " $choices " in *" $v "*) ;; *) choices="$choices $v" ;; esac
done
echo "Last release: $last"
n=0
for v in $choices; do
  n=$((n + 1))
  if [ $n -eq 1 ]; then echo "  $n) $v  (from the commits, default)"; else echo "  $n) $v"; fi
done
ask "Version [1]: "
pick=${REPLY:-1}
n=0
version=
for v in $choices; do
  n=$((n + 1))
  [ "$n" = "$pick" ] && version=$v
done
[ -n "$version" ] || die "no such choice: $pick"
git rev-parse -q --verify "refs/tags/$version" >/dev/null && die "$version is already tagged"

go test -race ./...
git-cliff --tag "$version" -o CHANGELOG.md
git add CHANGELOG.md
git commit -q -m "chore(release): $version"
git tag -a "$version" -m "$version"
echo "Committed and tagged $version locally."
undo="git tag -d $version && git reset --hard HEAD~1"

printf 'Push main and %s to origin? This publishes the release. [y/N] ' "$version"
read -r REPLY || REPLY=
case $REPLY in
  y | Y | yes)
    git push --atomic origin main "$version" ||
      die "push failed; nothing was pushed. Retry: git push --atomic origin main $version - or undo: $undo"
    echo "Pushed. release.yml is publishing $version." ;;
  *)
    echo "Not pushed. To undo: $undo" ;;
esac
