#!/usr/bin/env bash

set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/release.sh <version>

Example:
  scripts/release.sh v1.2.3

Run this from the Costory monorepo when you want an exact provider version
without shipping the app. It will:
  1) ensure the working tree is clean
  2) create and verify a signed tag terraform-provider/<version>
  3) push that tag to origin

Tag a commit that is on main; the sync workflow refuses anything else. It
checks the tree, publishes it as one "Release <version>" commit on public
main, and pushes the tag to terraform-provider-costory as <version>.
GoReleaser on that repository publishes the GitHub release for the Terraform
Registry. Merging to monorepo main does not publish. An app tag vX.Y.Z ships
the app and does not publish the provider.

This script refuses to run in the public mirror.
EOF
}

if [[ "${1:-}" == "-h" || "${1:-}" == "--help" ]]; then
  usage
  exit 0
fi

if [[ $# -ne 1 ]]; then
  usage
  exit 1
fi

version="$1"

if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "Error: version must match v<major>.<minor>.<patch> (e.g. v1.2.3)"
  exit 1
fi

root="$(git rev-parse --show-toplevel)"
if [[ ! -f "$root/terraform-provider/go.mod" || ! -f "$root/packages/back/package.json" ]]; then
  echo "Error: this repository is a read-only mirror. Cut the release from the Costory monorepo:"
  echo "  git tag terraform-provider/$version && git push origin terraform-provider/$version"
  exit 1
fi

if ! command -v gpg >/dev/null 2>&1; then
  echo "Error: gpg is required for signed tags."
  exit 1
fi

cd "$root"

if [[ -n "$(git status --porcelain)" ]]; then
  echo "Error: working tree is not clean. Commit or stash changes first."
  exit 1
fi

tag="terraform-provider/$version"

if git rev-parse "$tag" >/dev/null 2>&1; then
  echo "Error: tag '$tag' already exists."
  exit 1
fi

echo "Creating signed tag $tag..."
git tag -s "$tag" -m "Release $tag"

echo "Verifying tag signature..."
git tag -v "$tag"

echo "Pushing tag to origin..."
git push origin "$tag"

echo "Pushed $tag."
echo "The sync workflow mirrors it as $version. GoReleaser publishes that tag."
