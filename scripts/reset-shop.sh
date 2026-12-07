#!/usr/bin/env bash
# reset-shop.sh: put Online Boutique back in a fresh state before a test with an agent (Muse, poppy_agent.mjs).
#
# What it clears:
#   - redis-cart: every cart (shoppers', agents', the load generator's);
#   - identity-redis: the BFF's sessions (everyone is signed out of the shop), Poppy sessions and join codes
#     (bff:*), and agentservice's checkout links (agent:*).
# What it keeps: members' shop data (customer:*: points, tier, saved cards, preferences) and the LLM meter (llm:*).
# Then it restarts the shop's own deployments, and only those: the namespace holds other demos.
#
# It shows what it would do and changes nothing unless given --yes.
#
#   scripts/reset-shop.sh                    # dry run
#   scripts/reset-shop.sh --yes              # clear and restart
#   scripts/reset-shop.sh --yes --quiet-load # also stop the load generator, for logs with only your test in them
#   scripts/reset-shop.sh --resume-load      # start the load generator again
#
# NAMESPACE defaults to anguilla.
set -euo pipefail

NS="${NAMESPACE:-anguilla}"
APPLY=0 QUIET=0 RESUME=0
for a in "$@"; do
  case "$a" in
    --yes) APPLY=1 ;;
    --quiet-load) QUIET=1 ;;
    --resume-load) RESUME=1 ;;
    -h|--help) sed -n '2,18p' "$0"; exit 0 ;;
    *) echo "unknown option: $a" >&2; exit 2 ;;
  esac
done

SHOP=(frontend bff agentservice cartservice)
k() { kubectl -n "$NS" "$@"; }
redis() { k exec "deploy/$1" -- redis-cli "${@:2}"; }

if [[ $RESUME == 1 ]]; then
  k scale deploy/loadgenerator --replicas=1
  exit 0
fi

count() { redis "$1" --scan --pattern "$2" | wc -l | tr -d ' '; }
echo "namespace $NS"
echo "  redis-cart:     $(redis redis-cart dbsize) carts                      -> cleared"
echo "  identity-redis: $(count identity-redis 'bff:session:*') shop sessions             -> cleared (everyone signed out)"
echo "                  $(count identity-redis 'bff:poppy:*') Poppy sessions and codes   -> cleared"
echo "                  $(count identity-redis 'agent:*') agentservice keys           -> cleared"
echo "                  $(count identity-redis 'customer:*') member records             -> kept"
echo "  restart:        ${SHOP[*]}"
[[ $QUIET == 1 ]] && echo "  loadgenerator:  scaled to 0 (scripts/reset-shop.sh --resume-load to start it again)"

if [[ $APPLY != 1 ]]; then
  echo
  echo "Dry run: nothing changed. Run again with --yes to do it."
  exit 0
fi

# Stop the load generator first, so it does not refill carts while we clear them.
[[ $QUIET == 1 ]] && k scale deploy/loadgenerator --replicas=0

redis redis-cart FLUSHALL >/dev/null
for pattern in 'bff:*' 'agent:*'; do
  k exec deploy/identity-redis -- sh -c "redis-cli --scan --pattern '$pattern' | xargs -r -n 100 redis-cli UNLINK >/dev/null"
done

for d in "${SHOP[@]}"; do k rollout restart "deploy/$d" >/dev/null; done
for d in "${SHOP[@]}"; do k rollout status "deploy/$d" --timeout=300s; done

echo
echo "Fresh: $(redis redis-cart dbsize) carts, $(count identity-redis 'bff:*') BFF keys, $(count identity-redis 'agent:*') agent keys," \
  "$(count identity-redis 'customer:*') member records kept."
echo "Your browser's cookies still name the old session and cart: both are now empty, so the shop starts you fresh."
echo "Watch: kubectl -n $NS logs deploy/bff -c server -f | grep -E 'access:|poppy:'"
