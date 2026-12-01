"""Seal or verify a release bundle obtained from the approved Release pair job."""
import hashlib
import json
import re
import sys
import tarfile
from pathlib import Path

FILES = (
    "backend", "podtest-invoker", "podtest-lua-runner", "acceptance.jsonl",
    "podtest-stack.service", "podtest-artifacts.service", "podtest-grader.service",
    "podtest-execution@.service", "backend.oci.tar", "nginx.oci.tar",
)
IMAGES = ("backend", "nginx")


def file_hashes(root):
    hashes = {}
    for name in FILES:
        with (root / name).open("rb") as f:
            hashes[name] = hashlib.file_digest(f, "sha256").hexdigest()
    return hashes


def oci_image(root, name, sha):
    with tarfile.open(root / f"{name}.oci.tar", "r:") as archive:
        index = json.load(archive.extractfile("index.json"))["manifests"]
        if len(index) != 1:
            sys.exit("Expected exactly one OCI manifest per archive")
        tag = f"localhost/podtest-{name}:{sha}"
        if index[0].get("annotations", {}).get("org.opencontainers.image.ref.name") != tag:
            sys.exit(f"Unexpected OCI image reference: {name}")
        digest = index[0]["digest"]
        if not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
            sys.exit(f"Invalid OCI manifest digest: {name}")
        manifest = archive.extractfile("blobs/sha256/" + digest.removeprefix("sha256:")).read()
        if digest != "sha256:" + hashlib.sha256(manifest).hexdigest():
            sys.exit(f"OCI manifest digest mismatch: {name}")
        return {"tag": tag, "digest": digest,
                "id": json.loads(manifest)["config"]["digest"]}


mode, directory, podtest, invoker, *images = sys.argv[1:]
if not all(re.fullmatch(r"[0-9a-f]{40}", sha) for sha in (podtest, invoker)):
    sys.exit("Expected two full commit SHAs")
root = Path(directory)
path = root / "manifest.json"
if mode == "verify":
    expected = json.loads(path.read_text())
    if not set(images) <= set(expected["execution_images"]):
        sys.exit("Execution images must come from the accepted release")
    images = expected["execution_images"]
if len(images) != 2 or not all(re.fullmatch(r"[^\s@]+@sha256:[0-9a-f]{64}", img) for img in images):
    sys.exit("Standard shell and JavaScript accepted images must be pinned by digest")
actual = {"podtest_sha": podtest, "invoker_sha": invoker, "schema": "podtest.invoker.v1",
          "sha256": file_hashes(root), "execution_images": images,
          "compose_images": {name: oci_image(root, name, podtest) for name in IMAGES}}
if mode == "create":
    path.write_text(json.dumps(actual, indent=2, sort_keys=True) + "\n")
elif mode == "verify":
    if expected != actual:
        sys.exit("Release manifest does not match this SHA pair and artifact bundle")
    print(json.dumps(actual))
else:
    sys.exit("Expected create or verify")
