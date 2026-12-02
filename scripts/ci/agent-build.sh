#!/bin/sh
# Builds fbhub + filebrowser-agent for the Go <-> Rust contract test
# (agents.TestRealFbhub) in .woodpecker/main-ci.yml.
#
# The revision is the one agents/proto/hub/v1/hub.proto was vendored from, as
# recorded in agents/generate.go, so the test always runs against the exact
# Rust side this Go client was generated for. The vendored proto must be
# byte-identical to the agent repo's at that revision.
#
# Needs git, cargo, protoc and cmake (rust:*-bookworm + protobuf-compiler cmake).
#   AGENT_REPO  clone URL or path (default: the public GitHub repo)
#   AGENT_DIR   checkout directory (default: .agent-src; Go ./... skips dot dirs)
set -eu
REPO="${AGENT_REPO:-https://github.com/wutichai-aiitworks/filebrowser-agent.git}"
DIR="${AGENT_DIR:-.agent-src}"
REV="$(sed -n 's/.*revision \([0-9a-f]\{7,40\}\)).*/\1/p' agents/generate.go | head -n1)"
if [ -z "$REV" ]; then
  echo "agents/generate.go names no '(…, revision <sha>)'" >&2
  exit 1
fi

rm -rf "$DIR"
# A full (blobless) clone, so a short revision resolves whatever branch holds it.
git clone --quiet --filter=blob:none "$REPO" "$DIR"
if ! git -C "$DIR" checkout --quiet --detach "$REV" 2>/dev/null; then
  echo "revision $REV (agents/generate.go) is not in $REPO: push it first" >&2
  exit 1
fi
echo "filebrowser-agent at $(git -C "$DIR" rev-parse HEAD)"

if ! cmp agents/proto/hub/v1/hub.proto "$DIR/proto/hub/v1/hub.proto"; then
  echo "agents/proto/hub/v1/hub.proto differs from filebrowser-agent@$REV: re-vendor and regenerate (agents/generate.go)" >&2
  exit 1
fi

cd "$DIR"
cargo build --locked -p fbhub -p filebrowser-agent
ls -l target/debug/fbhub target/debug/filebrowser-agent
