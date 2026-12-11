"""Build the task ZIP, optionally overriding its base image."""

import argparse
import json
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("image", nargs="?")
parser.add_argument("output", type=Path)
args = parser.parse_args()

source = Path(__file__).resolve().parent / "package"
config = json.loads((source / "scripted_lua.json").read_text(encoding="utf-8"))
if args.image is not None:
    config["languages"][0]["image"] = args.image
with ZipFile(args.output, "w", compression=ZIP_DEFLATED) as package:
    package.writestr("scripted_lua.json", json.dumps(config, ensure_ascii=False))
    package.write(source / "runner.lua", "runner.lua")
    for name in ("Containerfile", "requirements.txt", "check_ping.py"):
        path = f"build/python_fastapi/{name}"
        package.write(source / path, path)
