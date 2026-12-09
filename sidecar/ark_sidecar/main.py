"""命令行入口：python -m ark_sidecar --role all --port 8970。"""
from __future__ import annotations

import argparse

from .app import create_app
from .config import DEFAULT_HOST, DEFAULT_PORT, Role


def main() -> None:
    parser = argparse.ArgumentParser(prog="ark-sidecar", description="Ark 本地模型服务")
    parser.add_argument(
        "--role",
        type=Role,
        default=Role.ALL,
        choices=list(Role),
        help="启动角色；P0 只使用 all",
    )
    parser.add_argument("--port", type=int, default=DEFAULT_PORT)
    args = parser.parse_args()

    import uvicorn

    uvicorn.run(create_app(args.role), host=DEFAULT_HOST, port=args.port, log_level="info")


if __name__ == "__main__":
    main()
