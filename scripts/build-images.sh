#!/usr/bin/env bash
# Build the session images in images/ (one per IDE) with the site's settings, then
# print the images: section to put in atelier.yaml. Run it on the Atelier host (Atelier
# never pulls an image it finds there), or push the result to your registry.
#
#   scripts/build-images.sh [tag]          # default tag: today, e.g. 2026.11.29
#
# Settings, from the environment (all optional):
#   CRAN_URL       an internal CRAN mirror for R (RStudio image)
#   PIP_INDEX_URL  an internal Python package index (JupyterLab and VS Code images)
#   TZ             the time zone sessions report (default Etc/UTC)
#   IMAGE_PREFIX   the image name prefix (default atelier/; a registry path also works)
#   IDES           which to build (default: rstudio code-server jupyterlab)
#   R              0 leaves R and krarkode out of the VS Code image (default 1)
#   PYTHON         0 leaves Python and its extensions out of the VS Code image
#                  (default 1)
#   QUARTO         0 leaves Quarto and its extension out of the VS Code image
#                  (default 1)
#   R_EXTRA_VERSIONS  more R versions for the VS Code image, beside its own, in
#                  /opt/R/<version> (space-separated, e.g. "4.4.3 4.3.3"; default none).
#                  Each must have a checksum in images/code-server/r-versions.sha256
#                  (4.0.5, 4.1.3, 4.2.3, 4.3.3, 4.4.3 and 4.5.2 do, for Ubuntu 24.04)
#   KRARKODE_VSIX  a local krarkode .vsix for the VS Code image, instead of the pinned
#                  release (to try a build of github.com/gkroken/krarkode)
#   BUILD_NETWORK  docker build --network (e.g. host, where containers' own network
#                  drops large packets and downloads stall)
#
# CA certificates go in images/ca/*.crt (see images/ca/README.md).
# Full build logs: .logs/build-image-<ide>.log.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
tag=${1:-$(date +%Y.%m.%d)}
prefix=${IMAGE_PREFIX:-atelier/}
ides=${IDES:-rstudio code-server jupyterlab}
case $tag in
  *[!A-Za-z0-9_.-]*|""|[.-]*) echo "build-images: bad tag \"$tag\"" >&2; exit 2 ;;
esac

for v in R PYTHON QUARTO; do
  case ${!v:-1} in
    0|1) ;;
    *) echo "build-images: $v must be 0 or 1, got \"${!v}\"" >&2; exit 2 ;;
  esac
done

ncrt=$(find "$root/images/ca" -maxdepth 1 -name '*.crt' | wc -l)
echo "build-images: tag $tag, $ncrt site CA certificate(s) from images/ca"

# A local krarkode .vsix replaces the Dockerfile's krarkode-1 stage (the pinned download).
krarkode_context=()
if [ -n "${KRARKODE_VSIX:-}" ]; then
  [ -f "$KRARKODE_VSIX" ] || { echo "build-images: KRARKODE_VSIX $KRARKODE_VSIX is not a file" >&2; exit 2; }
  kdir=$(mktemp -d); trap 'rm -rf "$kdir"' EXIT
  cp "$KRARKODE_VSIX" "$kdir/krarkode.vsix"
  # Labelled, so an image built this way can't pass for a release build (atelier-ef989d7-N1).
  krarkode_context=(--build-context "krarkode-1=$kdir"
    --label "org.atelier.krarkode=local $(basename "$KRARKODE_VSIX") sha256:$(sha256sum "$KRARKODE_VSIX" | cut -c1-64)")
  echo "build-images: krarkode from $KRARKODE_VSIX, not the pinned release"
fi

declare -A title=([rstudio]="RStudio" [code-server]="VS Code" [jupyterlab]="JupyterLab")
built=()
for ide in $ides; do
  [ -f "$root/images/$ide/Dockerfile" ] || { echo "build-images: no images/$ide/Dockerfile" >&2; exit 2; }
  ref="$prefix$ide:$tag"
  "$root/scripts/run-quiet.sh" "build-image-$ide" -- docker build \
    --file "$root/images/$ide/Dockerfile" \
    ${CRAN_URL:+--build-arg "CRAN_URL=$CRAN_URL"} \
    --build-arg "PIP_INDEX_URL=${PIP_INDEX_URL:-}" \
    --build-arg "TZ=${TZ:-Etc/UTC}" \
    --build-arg "R=${R:-1}" \
    --build-arg "PYTHON=${PYTHON:-1}" \
    --build-arg "QUARTO=${QUARTO:-1}" \
    --build-arg "R_EXTRA_VERSIONS=${R_EXTRA_VERSIONS:-}" \
    ${BUILD_NETWORK:+--network "$BUILD_NETWORK"} \
    "${krarkode_context[@]}" \
    --tag "$ref" "$root/images"
  if [ "$ide" = code-server ] && [ "${R:-1}" = 1 ]; then
    docker run --rm --network none --user 4242:4242 -e HOME=/tmp --entrypoint sh "$ref" \
      -c "$(cat "$root/images/code-server/check-r-restore.sh")" || { echo "build-images: $ref failed its R restore check" >&2; exit 1; }
  fi
  built+=("$ide=$ref")
done

echo
echo "# Paste into atelier.yaml, check with atelier -config-check, restart Atelier:"
echo "images:"
for b in "${built[@]}"; do
  ide=${b%%=*} ref=${b#*=}
  echo "  - name: $ide-${tag//./-}"
  echo "    title: ${title[$ide]:-$ide} ($tag)"
  echo "    reference: $ref"
  echo "    ides: [$ide]"
done
