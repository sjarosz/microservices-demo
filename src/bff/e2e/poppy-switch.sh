#!/bin/sh
# Turns Poppy (personal agents such as Muse) on or off while the site runs, for a before and after. No restart:
# the BFF looks at the switch in its Redis every two seconds. See docs/poppy.md.
#   src/bff/e2e/poppy-switch.sh on|off|status
# Set KUBE_CONTEXT, NAMESPACE and REDIS (the BFF's Redis deployment, default bff-redis) for your cluster.
set -eu
REDIS=${REDIS:-bff-redis}
k() { kubectl ${KUBE_CONTEXT:+--context "$KUBE_CONTEXT"} ${NAMESPACE:+-n "$NAMESPACE"} exec "deploy/$REDIS" -- redis-cli "$@"; }
case "${1:-status}" in
  on|off) k SET bff:poppy:switch "\"$1\"" >/dev/null; echo "Poppy is $1 (the BFF notices within two seconds)" ;;
  status) v=$(k GET bff:poppy:switch); case "$v" in *off*) echo "Poppy is off" ;; *) echo "Poppy is on" ;; esac ;;
  *) echo "usage: $0 on|off|status" >&2; exit 2 ;;
esac
