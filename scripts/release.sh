#!/usr/bin/env bash
#
# release.sh - cut a manual-manager release end to end.
#
# The automated form of the release checklist: it runs the full gate
# list (verify, lint, vulncheck, test), builds the release image with
# the version stamped in (docker build --build-arg VERSION), PROVES the
# stamp from the image itself (docker run --entrypoint ./manual-manager
# ... -version must print exactly `manual-manager vX.Y.Z` - the proof
# replaces the reference's parse-version-from-bare-binary step, because
# this product releases as a GHCR container image, not as files),
# creates the ANNOTATED tag vX.Y.Z, pushes it to the internal origin,
# and mirrors it to GitHub through scripts/publish.sh.
#
# The tag message IS the release note (no changelog file in this
# project). It is composed of exactly:
#   manual-manager vX.Y.Z
#   (blank line)
#   Gates: verify, lint, vulncheck, test green (YYYY-MM-DD)
#     - or "gates skipped per RELEASE_SKIP_GATES (YYYY-MM-DD)" when the
#       gates were skipped, so the record never lies -
#   (blank line)
#   Image: ghcr.io/clydesolve-limited/manual-manager:vX.Y.Z (published by CI on this tag)
#
# Usage:
#   scripts/release.sh [X.Y.Z] [--url GITHUB_URL] [--dry-run]
#   scripts/release.sh --version X.Y.Z [--dry-run]
#   scripts/release.sh --help
#   make release RELEASE_ARGS="X.Y.Z --dry-run"
#
# Options:
#   X.Y.Z             The release version. Also --version X.Y.Z, or env
#                     MANUALMANAGER_VERSION. A leading "v" is stripped;
#                     the value must match ^[0-9]+\.[0-9]+\.[0-9]+$.
#   --url URL         Public GitHub remote (also settable via env
#                     GITHUB_URL), passed through to scripts/publish.sh.
#                     When unset this is NOT a failure: the internal tag
#                     and its push still happen (a complete, honest
#                     state on their own) and the script prints the exact
#                     follow-up command to mirror later.
#   --dry-run         Run the gates and the image proof, print the composed
#                     tag message and the git commands that WOULD run;
#                     create no tag, push nothing. A dirty working tree
#                     warns and continues here; a real run still refuses.
#   -h, --help        This text.
#
# Environment:
#   GITHUB_URL        Same as --url (the Makefile exports it).
#   MANUALMANAGER_VERSION  Same as the X.Y.Z argument.
#   RELEASE_SKIP_GATES=1
#                     Skip the gate run. ONLY for re-running immediately
#                     after a gate run you trust; CI re-runs gates
#                     anyway. The tag message then records the skip
#                     instead of claiming green gates.
#
# Ordering safety: EVERYTHING is validated before any git write - a
# clean working tree (a release tags committed HEAD), a strict X.Y.Z
# version, and the tag absent locally AND on origin - and the gates run
# before those writes too, so a failing gate aborts before a tag exists
# anywhere.
#
# The release version is stamped into the image at build time from this
# script's argument; there is no version constant in main.go to bump,
# and this script never edits any source file.
#
set -euo pipefail

usage() {
  sed -n '2,65p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

# Placeholder public remote, used ONLY to compose the follow-up mirror
# command under --dry-run when no --url/GITHUB_URL is given (the same
# URL publish.sh substitutes as its own placeholder).
PLACEHOLDER_URL="https://github.com/Clydesolve-Limited/manual-manager"

# The release artifact: this product ships a GHCR image, not dist/
# files, so the tag message records the image reference (published by
# CI on the tag) instead of file hashes.
IMAGE_REPO="ghcr.io/clydesolve-limited/manual-manager"

# ---------------------------------------------------------------------------
# Arguments
# ---------------------------------------------------------------------------
GITHUB_URL="${GITHUB_URL:-}"
ARG_VERSION=""
ENV_VERSION="${MANUALMANAGER_VERSION:-}"
DRY_RUN=0

while [ $# -gt 0 ]; do
  case "$1" in
    --version)   [ $# -ge 2 ] || { echo "error: --version needs a value" >&2; exit 2; }
                 ARG_VERSION="$2"; shift 2 ;;
    --version=*) ARG_VERSION="${1#--version=}"; shift ;;
    --url)       [ $# -ge 2 ] || { echo "error: --url needs a value" >&2; exit 2; }
                 GITHUB_URL="$2"; shift 2 ;;
    --url=*)     GITHUB_URL="${1#--url=}"; shift ;;
    --dry-run)   DRY_RUN=1; shift ;;
    -h|--help)   usage; exit 0 ;;
    -*)          echo "error: unknown option: $1 (see --help)" >&2; exit 2 ;;
    *)
      if [ -n "$ARG_VERSION" ]; then
        echo "error: version given twice ('$ARG_VERSION' and '$1') (see --help)" >&2; exit 2
      fi
      ARG_VERSION="$1"; shift ;;
  esac
done

# ---------------------------------------------------------------------------
# Version: SINGLE SOURCE = this argument (or --version / env), proved
# later by the built image's own -version. A leading "v" is stripped;
# both sources may be given but must agree; a missing or malformed
# version fails here, before anything else happens.
# ---------------------------------------------------------------------------
ARG_VERSION="${ARG_VERSION#v}"
ENV_VERSION="${ENV_VERSION#v}"
if [ -n "$ARG_VERSION" ] && [ -n "$ENV_VERSION" ] && [ "$ARG_VERSION" != "$ENV_VERSION" ]; then
  {
    echo "error: conflicting versions: argument says '$ARG_VERSION', MANUALMANAGER_VERSION says '$ENV_VERSION'."
    echo "Pass exactly one (or make them agree), then re-run. Nothing was tagged or pushed."
  } >&2
  exit 2
fi
VERSION="${ARG_VERSION:-$ENV_VERSION}"
if [ -z "$VERSION" ]; then
  {
    echo "error: no version given. Pass X.Y.Z (or --version X.Y.Z, or set MANUALMANAGER_VERSION)."
    echo "Example: scripts/release.sh 0.1.0 --dry-run"
  } >&2
  exit 2
fi
if ! printf '%s\n' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
  {
    echo "error: version '$VERSION' is not a release X.Y.Z (^[0-9]+\.[0-9]+\.[0-9]+$, a leading v is stripped)."
    echo "Nothing was tagged or pushed."
  } >&2
  exit 2
fi
TAG="v$VERSION"

# ---------------------------------------------------------------------------
# The gate list, in order. Exactly the Makefile's documented set, in
# `make help` order: there are no other tiers in this project, so none
# are invented for the release record.
# ---------------------------------------------------------------------------
GATES=(verify lint vulncheck test)
GATES_CSV=""
for g in "${GATES[@]}"; do GATES_CSV+="${GATES_CSV:+, }$g"; done

# Tool preflight: sha256sum is kept in the list deliberately - it stays
# part of the documented release toolchain even though the artifact is
# now an image rather than hashed files.
for tool in git make go sha256sum docker; do
  command -v "$tool" >/dev/null 2>&1 || {
    echo "error: $tool not found on PATH" >&2; exit 1; }
done

REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null)" || {
  echo "error: not inside a git repository" >&2; exit 1; }
cd "$REPO_ROOT"

# ---------------------------------------------------------------------------
# (a) Clean working tree: a release tags committed HEAD, so nothing
#     uncommitted may ride along. A REAL run refuses outright.
#     --dry-run warns and continues (the publish.sh convention): a dry
#     run writes nothing, so it may inspect the tree it is actually
#     given.
# ---------------------------------------------------------------------------
STATUS="$(git status --porcelain)"
if [ -n "$STATUS" ]; then
  if [ "$DRY_RUN" -eq 1 ]; then
    echo "warning: working tree is dirty; --dry-run continues against committed HEAD." >&2
    printf '%s\n' "$STATUS" >&2
  else
    {
      echo "error: refusing to release from a dirty working tree."
      echo "A release tags committed HEAD; commit (or stash) first, then re-run. Dirty entries:"
      printf '%s\n' "$STATUS"
    } >&2
    exit 1
  fi
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/manual-manager-release-XXXXXX")"
on_exit() {
  local rc=$?
  if [ "$rc" -eq 0 ]; then
    rm -rf "$WORK"
  else
    echo "note: work dir kept for inspection: $WORK" >&2
  fi
}
trap on_exit EXIT

echo "== version (single source: this argument; proved by the image below) =="
echo "  version: $VERSION -> tag $TAG"

# ---------------------------------------------------------------------------
# (b) The tag must not exist locally or on origin.
# ---------------------------------------------------------------------------
echo "== tag preconditions ($TAG) =="
if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then
  {
    echo "error: tag $TAG already exists locally (points at $(git rev-parse --short "$TAG^{}"))."
    echo "Refusing: a release tags a new version. If this tag must be re-cut,"
    echo "delete it deliberately (git tag -d $TAG) after deciding what to do"
    echo "with the copy already on origin. Nothing was tagged or pushed."
  } >&2
  exit 1
fi
if ! git remote get-url origin >/dev/null 2>&1; then
  echo "error: no 'origin' remote configured; the internal push needs it." >&2
  exit 1
fi
if ! ORIGIN_REFS="$(git ls-remote --tags origin "refs/tags/$TAG")"; then
  {
    echo "error: could not query origin for existing tags (git ls-remote failed)."
    echo "Fix remote access and re-run; nothing was written."
  } >&2
  exit 1
fi
if [ -n "$ORIGIN_REFS" ]; then
  {
    echo "error: tag $TAG already exists on origin:"
    printf '%s\n' "$ORIGIN_REFS"
    echo "Refusing: nothing was tagged or pushed."
  } >&2
  exit 1
fi
echo "  absent locally and on origin: OK"

# ---------------------------------------------------------------------------
# (c) GITHUB_URL is optional: the internal tag alone is a complete,
#     honest state - the internal push and the mirror split, mirror
#     later. Not a failure.
# ---------------------------------------------------------------------------
if [ -z "$GITHUB_URL" ]; then
  cat <<EOF

NOTE: no GITHUB_URL set - the internal tag push and the GitHub mirror are SPLIT.
  This run creates and pushes the internal tag only (a complete,
  honest state on its own); mirror to GitHub later with:
    scripts/publish.sh --tag $TAG
EOF
fi
echo

# ---------------------------------------------------------------------------
# Gates: ordered, timed, PASS/FAIL per gate, abort on the first failure
# with that gate's log tail - always before any tag or push exists.
# ---------------------------------------------------------------------------
GATES_RAN=1
if [ "${RELEASE_SKIP_GATES:-0}" = "1" ]; then
  GATES_RAN=0
  echo "=============================================================="
  echo "!! WARNING: RELEASE_SKIP_GATES=1 - GATES SKIPPED:"
  echo "!!   $GATES_CSV"
  echo "!! Only for re-running immediately after a gate run you trust;"
  echo "!! CI re-runs gates anyway. The tag message records the skip."
  echo "=============================================================="
else
  echo "== gates (${#GATES[@]}) =="
  mkdir -p "$WORK/gates"
  i=0
  for gate in "${GATES[@]}"; do
    i=$((i + 1))
    echo
    echo "[$i/${#GATES[@]}] make $gate"
    t0="$(date +%s)"
    if make "$gate" 2>&1 | tee "$WORK/gates/$gate.log"; then
      echo "  PASS $gate ($(( $(date +%s) - t0 ))s)"
    else
      rc=$?
      echo "  FAIL $gate (exit $rc, $(( $(date +%s) - t0 ))s)" >&2
      echo "--- last 40 lines of the make $gate log ($WORK/gates/$gate.log) ---" >&2
      tail -n 40 "$WORK/gates/$gate.log" >&2
      echo "--- end of log ---" >&2
      echo "error: gate '$gate' failed - aborting before any tag or push." >&2
      exit 1
    fi
  done
  echo
  echo "all gates green: $GATES_CSV ($(date +%F))"
fi

# ---------------------------------------------------------------------------
# Image + pre-tag proof: THE artifact of this release is the GHCR
# image, built here with the version stamped through
# --build-arg VERSION (Dockerfile: -X main.version). The image's own
# -version must print EXACTLY `manual-manager vX.Y.Z`: the Dockerfile
# has no ENTRYPOINT (compose depends on its CMD), so the proof runs the
# binary through --entrypoint. A wrong or missing stamp must never be
# tagged.
# ---------------------------------------------------------------------------
echo "== image (pre-tag proof) =="
# The Dockerfile stamps -X main.version verbatim and its own header
# documents `--build-arg VERSION=v1.2.3`: the "v" must be part of the
# build arg for -version to print `manual-manager vX.Y.Z`. The image
# TAG stays the bare X.Y.Z (manual-manager:0.1.0).
docker build --build-arg VERSION="v$VERSION" -t "manual-manager:$VERSION" .
if ! PROOF="$(docker run --rm --entrypoint ./manual-manager "manual-manager:$VERSION" -version)"; then
  {
    echo "error: 'docker run --entrypoint ./manual-manager manual-manager:$VERSION -version' failed."
    echo "Refusing to tag: the image's own -version must prove the stamp."
    echo "Nothing was tagged or pushed."
  } >&2
  exit 1
fi
if [ "$PROOF" != "manual-manager v$VERSION" ]; then
  {
    echo "error: image proof failed."
    echo "  expected exactly: manual-manager v$VERSION"
    echo "  got:              $PROOF"
    echo "Refusing to tag: a silently ignored build-arg can never ship."
    echo "Nothing was tagged or pushed."
  } >&2
  exit 1
fi
echo "  proof: -version reports exactly 'manual-manager v$VERSION'"

# ---------------------------------------------------------------------------
# Tag message = the release note (no changelog file; ASCII only). No
# dist/ files exist: the artifact is the image reference, published by
# CI after the tag lands.
# ---------------------------------------------------------------------------
TODAY="$(date +%F)"
if [ "$GATES_RAN" -eq 1 ]; then
  GATE_LINE="Gates: ${GATES_CSV} green (${TODAY})"
else
  GATE_LINE="gates skipped per RELEASE_SKIP_GATES (${TODAY})"
fi
TAG_MSG="manual-manager ${TAG}

${GATE_LINE}

Image: ${IMAGE_REPO}:v${VERSION} (published by CI on this tag)"

# ---------------------------------------------------------------------------
# Dry run: show the message and the commands; write nothing.
# ---------------------------------------------------------------------------
if [ "$DRY_RUN" -eq 1 ]; then
  echo
  echo "== dry-run: composed tag message (would be the release note) =="
  printf '%s\n' "$TAG_MSG"
  echo
  echo "== dry-run: git commands that WOULD run =="
  echo "  git tag -a $TAG -F <the message file above>"
  echo "  git push origin $TAG"
  if [ -n "$GITHUB_URL" ]; then
    echo "  GITHUB_URL=$GITHUB_URL ./scripts/publish.sh --tag $TAG"
  else
    echo "  (no GITHUB_URL - internal push only; mirror later with:)"
    echo "  GITHUB_URL=$PLACEHOLDER_URL ./scripts/publish.sh --tag $TAG"
    echo "    ^ PLACEHOLDER remote - no --url/GITHUB_URL given; substitute the"
    echo "      real one for a real mirror (or run publish.sh's own --dry-run)."
  fi
  echo
  echo "== dry-run summary =="
  echo "version : $VERSION"
  if [ "$GATES_RAN" -eq 1 ]; then
    echo "gates   : all green ($GATES_CSV, ${TODAY})"
  else
    echo "gates   : SKIPPED (RELEASE_SKIP_GATES=1)"
  fi
  echo "image   : manual-manager:$VERSION built + proved ($PROOF)"
  echo "artifact: ${IMAGE_REPO}:v${VERSION} (published by CI on this tag)"
  echo "tag     : NOT created (dry-run); nothing pushed."
  echo "reminder: no version bump needed - the release version is stamped into"
  echo "          the image at build time from this script's argument."
  exit 0
fi

# ---------------------------------------------------------------------------
# Tag + push to the internal origin - the first git writes, after every
# validation above.
# ---------------------------------------------------------------------------
echo "== tag =="
MSG_FILE="$WORK/tag-message.txt"
printf '%s\n' "$TAG_MSG" > "$MSG_FILE"
git tag -a "$TAG" -F "$MSG_FILE"
echo "  created: $TAG -> $(git rev-parse --short "$TAG^{}") (annotated)"

echo "== push to origin =="
if ! git push origin "$TAG"; then
  {
    echo "error: $TAG was created in this clone but the push to origin failed."
    echo "Nothing is on the remote. Push it when origin is reachable:"
    echo "  git push origin $TAG"
  } >&2
  exit 1
fi
# The push itself succeeded above; this is a READ used only to VERIFY it.
# Wrapped with the same diagnostic pattern as the pre-push query (~line 215)
# so a failing read cannot die on git's raw error and read like a push
# failure when the tag is in fact on origin.
if ! ORIGIN_REFS="$(git ls-remote --tags origin "refs/tags/$TAG")"; then
  {
    echo "error: the push SUCCEEDED ($TAG was accepted by origin), but the"
    echo "post-push verification query failed (git ls-remote could not read origin)."
    echo "This is NOT a push failure - the tag is on the remote; only the"
    echo "read-back check failed. Verify when origin is reachable:"
    echo "  git ls-remote --tags origin refs/tags/$TAG"
  } >&2
  exit 1
fi
if [ -z "$ORIGIN_REFS" ]; then
  echo "error: push reported success but $TAG is not visible on origin; investigate before mirroring." >&2
  exit 1
fi
echo "  pushed + verified: $TAG on origin ($(git remote get-url origin))"

# ---------------------------------------------------------------------------
# Mirror to GitHub via scripts/publish.sh (snapshot tag now; CI builds
# the image and creates the GitHub Release when that tag runs).
# ---------------------------------------------------------------------------
if [ -n "$GITHUB_URL" ]; then
  echo "== mirror to GitHub (scripts/publish.sh --tag $TAG) =="
  if ! GITHUB_URL="$GITHUB_URL" ./scripts/publish.sh --tag "$TAG"; then
    {
      echo "error: the internal release is complete (tag $TAG on origin), but the"
      echo "GitHub mirror failed. Re-run the mirror when ready:"
      echo "  GITHUB_URL=$GITHUB_URL ./scripts/publish.sh --tag $TAG"
    } >&2
    exit 1
  fi
else
  echo
  echo "== mirror to GitHub =="
  echo "not run (no GITHUB_URL). Mirror with:"
  echo "  scripts/publish.sh --tag $TAG"
fi

# ---------------------------------------------------------------------------
# Summary
# ---------------------------------------------------------------------------
echo
echo "== release summary =="
echo "version   : $VERSION (tag $TAG)"
if [ "$GATES_RAN" -eq 1 ]; then
  echo "gates     : all green ($GATES_CSV, ${TODAY})"
else
  echo "gates     : SKIPPED (RELEASE_SKIP_GATES=1)"
fi
echo "image     : manual-manager:$VERSION built + proved ($PROOF)"
echo "artifact  : ${IMAGE_REPO}:v${VERSION} (published by CI on this tag)"
echo "tag       : created + pushed to origin"
if [ -n "$GITHUB_URL" ]; then
  echo "github    : mirrored via scripts/publish.sh --tag $TAG"
else
  echo "github    : not mirrored yet - run: scripts/publish.sh --tag $TAG"
fi
echo "reminder  : no version bump needed - the release version is stamped into"
echo "            the image at build time from this script's argument."
