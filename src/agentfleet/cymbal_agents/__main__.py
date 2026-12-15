"""python -m cymbal_agents <role>: mcp-account, mcp-invest, concierge, account, markets or trading."""

import sys


def run(role: str) -> None:
    if role == "mcp-account":
        from .mcp_account import main
        main()
    elif role == "mcp-invest":
        from .mcp_invest import main
        main()
    elif role == "concierge":
        from .concierge import main
        main()
    elif role in ("account", "markets", "trading"):
        from .experts import main
        main(role)
    else:
        raise SystemExit(__doc__)


if __name__ == "__main__":
    run(sys.argv[1] if len(sys.argv) > 1 else "")
