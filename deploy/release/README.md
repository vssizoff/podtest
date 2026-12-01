# Release pair (C1)

Use the `Release pair` GitHub workflow from an approved ref. Supply full commits
for Podtest and Invoker, not branches. Configure the `release-pair` environment
with required reviewers and a dedicated, disposable `podtest-release` runner.
Do not put a deployment socket, production secrets, or persistent host state on
this runner. If Invoker is private, use a read-only checkout token scoped to it.

Runner requirements: rootless Podman and its API socket, OpenSSL, curl, Python
3.11+, Go, protoc 36.1, the Invoker Zig toolchain, protobuf-c and its protoc plugin,
gRPC C, libcurl and Lua 5.5 development/runtime libraries. Set environment variables
`RELEASE_PODMAN_SOCKET`, `RELEASE_LUA_LIBRARIES`, `RELEASE_STANDARD_SH_IMAGE`, and
`RELEASE_STANDARD_JS_IMAGE` in GitHub. The latter two are full image references
with digests. Configure the runner's trusted library paths (and optionally
`PODTEST_GRPC_PREFIX`) before starting it. Release acceptance covers Standard v1
shell and JavaScript and scripted Lua; do not add untested images to the bundle.

Deploy only the artifact from a successful, approved run for those exact SHAs.
The artifact contains the acceptance report, binaries, systemd units, two OCI
archives and `manifest.json`. The manifest is an integrity check, not a signature:
obtain it from the trusted run, keep it with its files, and do not regenerate it
on the controller. Keep the bundle directory read-only during deployment. Keep
the previous accepted bundle and configuration for rollback.

```sh
python3 deploy/release/manifest.py verify "$RELEASE_DIR" "$PODTEST_SHA" "$INVOKER_SHA"
python3 deploy/release/check-acceptance.py "$RELEASE_DIR/acceptance.jsonl"
```

Ansible verifies the local bundle and checks the loaded image IDs and digests
before service stops or migrations. If deploying manually, perform the same
checks; load the approved archives, select them with `compose.release.yaml`, and
use the matching checkout. Do not rebuild or use `:dev` in this path. Archive
hashes pin what was built, not the Dockerfiles' upstream base tags.
