#!/usr/bin/env bash
# Fail when terraform-provider/ is not safe to publish.
# The sync workflow runs this before it pushes the public mirror.
# A release tag is what publishes the tree; this script is the gate.
# Only the current tree is published (one snapshot commit per release), so
# commit messages and history are not checked here.

set -euo pipefail

root="$(git rev-parse --show-toplevel)"
cd "$root"

fail=0

note() {
  echo "$1" >&2
  fail=1
}

allowed='
.github
.gitignore
.golangci.yml
.goreleaser.yml
README.md
SECURITY.md
docs
examples
go.mod
go.sum
internal
main.go
scripts
templates
terraform-registry-manifest.json
'

while IFS= read -r name; do
  [[ -z "$name" ]] && continue
  if ! grep -F -x -q "$name" <<<"$allowed"; then
    note "terraform-provider/${name} is not on the public allowlist."
  fi
done < <(git ls-files terraform-provider | awk -F/ 'NF >= 2 { print $2 }' | sort -u)

while IFS= read -r path; do
  base="${path##*/}"
  case "$base" in
    .env | *.env | *.pem | *.key | id_rsa | id_ed25519 | credentials.json | *.p12 | *.pfx)
      note "Refusing credential-shaped file ${path}."
      ;;
  esac
  case "$path" in
    terraform-provider/README.md | terraform-provider/SECURITY.md) ;;
    terraform-provider/docs/*.md | terraform-provider/docs/*/*.md) ;;
    *.md | *.mdx | *.rst | *.adoc)
      note "Refusing ${path}. The published docs are README.md, SECURITY.md, and the registry pages under docs/. Other write-ups stay in docs/specs/."
      ;;
  esac
done < <(git ls-files terraform-provider)

# Names live outside this tree so the published repo does not contain the list.
# GitHub secret scanning does not know them.
if [[ -f "$root/packages/back/package.json" ]]; then
  denylist="$root/.github/terraform-provider-customer-names.txt"
  if [[ ! -f "$denylist" ]]; then
    note "Missing ${denylist}."
  else
    while IFS= read -r name || [[ -n "$name" ]]; do
      name="${name%%#*}"
      name="${name#"${name%%[![:space:]]*}"}"
      name="${name%"${name##*[![:space:]]}"}"
      [[ -z "$name" ]] && continue
      if git grep -n -I -i -F -e "$name" -- terraform-provider; then
        note "Customer name \"${name}\" is in terraform-provider/."
      fi
    done <"$denylist"
  fi
fi

# The denylist itself names the hosts it rejects. Skip that file so the
# pattern source is not treated as a leak.
if git grep -n -E -I \
  -e 'linear\.app' \
  -e 'notion\.(so|site|com)' \
  -e 'costory-production' \
  -e 'costory-dev0' \
  -e 'cstry-export' \
  -e 'slack\.com/archives' \
  -e 'metadata\.google\.internal' \
  -e '[a-zA-Z0-9.-]+\.internal([^a-zA-Z0-9.-]|$)' \
  -- terraform-provider \
  ':!terraform-provider/scripts/check-public-tree.sh'; then
  note "Internal link or hostname in terraform-provider/."
fi

cd "$root/terraform-provider"

if grep -E -q '^[[:space:]]*replace([[:space:]]|$)' go.mod; then
  note "go.mod must not contain a replace directive. The published module cannot point outside this tree."
fi

if ! command -v go >/dev/null 2>&1; then
  note "go is not on PATH; cannot verify imports."
else
  replaced="$(go list -m -f '{{if .Replace}}{{.Path}} => {{.Replace.Path}}{{end}}' all)"
  if [[ -n "$replaced" ]]; then
    note "A module replace points outside the published module:"
    echo "$replaced" >&2
  fi

  imports="$(go list -f '{{join .Imports "\n"}}{{"\n"}}{{join .TestImports "\n"}}{{"\n"}}{{join .XTestImports "\n"}}' ./...)"
  outside="$(printf '%s\n' "$imports" | grep 'github.com/costory-io/' | grep -v '^github.com/costory-io/costory-terraform\($\|/\)' || true)"
  if [[ -n "$outside" ]]; then
    note "Import outside github.com/costory-io/costory-terraform:"
    echo "$outside" >&2
  fi
fi

if [[ "$fail" -ne 0 ]]; then
  echo "terraform-provider/ is not safe to publish." >&2
  exit 1
fi

echo "terraform-provider/ is safe to publish."
