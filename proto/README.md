# Invoker control v1

The canonical schema is `podtest/invoker/v1/control.proto` in this repository.
Edit it here first, regenerate Go bindings with `bash proto/generate-go.sh
--write` (protoc 36.1; Go plugin versions are pinned in the script), and commit.
Then copy those exact bytes into Invoker's `proto/control.proto` and record the
full Podtest commit in its `proto/control.podtest-sha`. The pin identifies the
schema source, not necessarily the Backend release commit. With the pin in local
Git history, `bash proto/check-invoker.sh ../podtestInvoker` checks both the
pinned bytes and the release checkout; `bash proto/generate-go.sh` checks the
checked-in Go output. Invoker generates its protobuf-c bindings during build.

Do not promote `control-v2-proposal.proto` or infer semantic compatibility from
the proto diff alone: Backend also validates event kinds and unknown fields.
