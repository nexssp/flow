#!/usr/bin/env bash
set -euo pipefail
test_dir=$(mktemp -d)
trap 'rm -rf "$test_dir"' EXIT
for tag in v1.2.3 v1.2.3-rc.1+build.5; do bash validate-release-tag.sh "$tag"; done
for tag in v1.2 v01.2.3 v1.2.3-01 v1.2.3+; do
  if bash validate-release-tag.sh "$tag" >/dev/null 2>&1; then
    echo "::error::Accepted invalid release tag: $tag"
    exit 1
  fi
done
mkdir "$test_dir/bin"
calls="$test_dir/calls"
: > "$calls"
export NFLOW_TEST_CALLS="$calls" NFLOW_TEST_TAG=v1.2
cat > "$test_dir/bin/curl" <<'EOF'
#!/bin/sh
set -eu
url= output=
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) output=$2; shift 2 ;;
    --retry|--retry-delay) shift 2 ;;
    -*) shift ;;
    *) url=$1; shift ;;
  esac
done
printf '%s\n' "$url" >> "$NFLOW_TEST_CALLS"
case "$url" in
  */releases/latest) printf '{\n  "tag_name": "%s"\n}\n' "$NFLOW_TEST_TAG" > "$output" ;;
  *) exit 1 ;;
esac
EOF
chmod +x "$test_dir/bin/curl"
for version in garbage 1.2 01.2.3 1.2.3-01 1.2.3+; do
  before=$(wc -l < "$calls")
  if PATH="$test_dir/bin:$PATH" sh install.sh "$version" "$test_dir/invalid" >"$test_dir/out" 2>&1; then
    echo "::error::Accepted invalid installer version: $version"
    exit 1
  fi
  grep -F "invalid release version: $version" "$test_dir/out" >/dev/null
  [ "$(wc -l < "$calls")" -eq "$before" ] || { echo "::error::Downloaded assets for invalid version: $version"; exit 1; }
done
if PATH="$test_dir/bin:$PATH" sh install.sh latest "$test_dir/latest" >"$test_dir/out" 2>&1; then
  echo '::error::Accepted invalid latest-release tag'
  exit 1
fi
grep -F 'invalid release version: 1.2' "$test_dir/out" >/dev/null
[ "$(wc -l < "$calls")" -eq 1 ] || { echo '::error::Invalid latest tag triggered asset downloads'; exit 1; }
if PATH="$test_dir/bin:$PATH" sh install.sh '1.2.3-rc.1+build.5' "$test_dir/valid" >"$test_dir/out" 2>&1; then
  echo '::error::Expected the offline download stub to stop installation'
  exit 1
fi
grep -F 'could not download checksums for v1.2.3-rc.1+build.5.' "$test_dir/out" >/dev/null
grep -F 'https://github.com/nexssp/flow/releases/download/v1.2.3-rc.1+build.5/nflow_1.2.3-rc.1+build.5_checksums.txt' "$calls" >/dev/null

