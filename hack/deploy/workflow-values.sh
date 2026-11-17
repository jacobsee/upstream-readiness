#!/bin/sh
# Prints a Helm values file holding every workflow file in a directory:
#
#   helm upgrade --install ur helm/upstream-readiness -f env.yaml \
#     -f <(sh hack/deploy/workflow-values.sh workflows)
#
# Fails on a directory with no *.yaml files rather than printing an empty map.
set -eu

dir=${1:?usage: workflow-values.sh <dir>}
found=

for f in "$dir"/*.yaml; do
  [ -e "$f" ] || continue
  if [ -z "$found" ]; then
    printf 'workflows:\n  files:\n'
    found=1
  fi
  # |2 states the indent, so the block is safe whatever a file starts with.
  printf '    %s: |2\n' "$(basename "$f")"
  sed '/./s/^/      /' "$f"
done

if [ -z "$found" ]; then
  echo "error: no *.yaml files in $dir" >&2
  exit 1
fi
