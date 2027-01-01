#!/usr/bin/env python3
"""Print a validated non-secret instance field for the Termux wrappers."""
import argparse
from pathlib import Path
from prepare_instance import read_instance

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--instance", required=True, type=Path)
parser.add_argument("--field", required=True, choices=("game-port", "db-port", "admin-port", "ready", "target"))
args = parser.parse_args()
marker = read_instance(args.instance)
if args.field.endswith("-port"):
    print(marker["ports"][{"game-port": "game", "db-port": "postgres", "admin-port": "admin"}[args.field]])
elif args.field == "ready":
    print("yes" if marker["readyForStart"] else "no")
else:
    print(marker["target"])
