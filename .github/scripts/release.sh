#!/usr/bin/env bash
# This repository's files become those of ZOKA ID's kit/sdk as the release <version> has it — all but .github, which
# is this repository's own —, package.json says the release's version, and the one commit "ZOKA ID <version>" is
# tagged <version>. Go takes the module, npm the package and GitHub the action uptime at that tag.
#
#   .github/scripts/release.sh <version> <a checkout of github.com/zokaid/zokaid at that release>
#
# A version is published once: a tag this repository has already is left as it is, since Go's module proxy keeps
# for good what it first saw under a version. The branch and the tag are pushed together or not at all, and never
# forced. The workflow release runs it.
set -euo pipefail

version="${1:?the release, as v1.2.3}"
zokaid="${2:?a checkout of ZOKA ID at that release}"
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "::error::$version is not a release of ZOKA ID (v1.2.3)"; exit 1; }
kit="$(cd "$zokaid/kit/sdk" 2>/dev/null && pwd)" || { echo "::error::ZOKA ID $version has no kit/sdk"; exit 1; }
cd "$(dirname "$0")/../.."
case "$(git remote get-url origin)" in
  *github.com[:/]zokaid/sdk | *github.com[:/]zokaid/sdk.git) ;;
  *) echo "::error::$(pwd) is not a checkout of github.com/zokaid/sdk"; exit 1 ;;
esac

if [ -n "$(git ls-remote --tags origin "refs/tags/$version")" ]; then
  echo "::notice title=The SDK::$version is published already, and is left as it is"
  exit 0
fi

git rm -rq --ignore-unmatch -- . ':(exclude).github'
cp -R "$kit/." .
node -e '
  const fs = require("fs")
  const p = JSON.parse(fs.readFileSync("package.json", "utf8"))
  p.version = process.argv[1]
  fs.writeFileSync("package.json", JSON.stringify(p, null, 2) + "\n")' "${version#v}"
git add -A
git -c user.name='github-actions[bot]' -c user.email='41898282+github-actions[bot]@users.noreply.github.com' \
  commit -q --allow-empty -m "ZOKA ID $version"
git tag "$version"
git push -q --atomic origin HEAD:refs/heads/main "refs/tags/$version"

echo "::notice title=The SDK::published $version"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  echo "The SDK is published as \`$version\`, from ZOKA ID $version." >> "$GITHUB_STEP_SUMMARY"
fi
