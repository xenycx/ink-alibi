#!/usr/bin/env bash
# Builds Ink Alibi, loads the image into the RivetPanel host's Docker under a
# NEW tag (the panel caches per tag) and prints the tag. Then point the panel
# app at it:  PUT /api/v1/bots/<app-id>/container {"image":"docker.io/library/<tag>"}
# Never use the panel's "pull" button: the image is not in a registry.
# Needs Docker here and `ssh 8gb` with passwordless sudo there.
set -euo pipefail
cd "$(dirname "$0")/.."

make test
make build
tag="inkalibi:$(cat VERSION)-$(date -u +%Y%m%d-%H%M)"
docker build -q -t "$tag" .
echo "shipping $tag to the panel host…"
docker save "$tag" | gzip -1 | ssh 8gb 'gunzip | sudo docker load'
echo
echo "loaded $tag; set the app image to docker.io/library/$tag"
