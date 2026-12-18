#!/usr/bin/env python3
"""Run the historical Qwen Cloud and MiniMax command-risk benchmark."""
import argparse
from pathlib import Path
import runpy


if __name__ == "__main__":
    parser = argparse.ArgumentParser(
        description=__doc__,
        epilog="Set LOBSLAW_QWEN_API_KEY and LOBSLAW_MINIMAX_API_KEY. Results go to bench-plan.json.",
    )
    parser.parse_args()
    benchmark = runpy.run_path(str(Path(__file__).with_name("bench-command-risk.py")))
    benchmark["legacy_main"](plan=True)
