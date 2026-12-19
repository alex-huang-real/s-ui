#!/bin/sh
# Build tags and the linker flags that go with them, for every pipeline.
#
#   . ./build-tags.sh
#   TAGS=$(tags_for docker)   # assign, so a bad profile aborts under set -e
#   go build -tags "$TAGS" -ldflags "$(ldflags_for docker)" ...
#
# Without tags sing-box swaps in the stubs from core/register_*_stub.go.
#
#   profile   linkname  cronet   used by
#   agent     yes       -        standalone Linux Agent with embedded sing-box
#   test      yes       -        go test; release.yml's non-naive targets
#   dev       yes       musl     build.sh
#   release   yes       musl     release.yml, naive targets only
#   windows   yes       purego   release.yml, build-windows
#   docker    -         purego   Dockerfile, Dockerfile.frontend-artifact
#
# with_musl links a prebuilt musl libcronet.a and needs the Chromium toolchain
# release.yml sets up; without it the linker fails with "cannot find
# -l:libcronet.a". The linkname tags require -checklinkname=0, which is why
# ldflags_for exists -- the pair used to be kept in step by hand in three files.

BASE_TAGS="with_quic,with_grpc,with_utls,with_acme,with_gvisor,with_tailscale,with_cloudflared,with_openconnect,with_openvpn"
LINKNAME_TAGS="badlinkname,tfogo_checklinkname0"
NAIVE_TAGS="with_naive_outbound"

tags_for() {
    case "$1" in
        agent)       echo "with_quic,with_utls,${LINKNAME_TAGS}" ;;
        test)        echo "${BASE_TAGS},${LINKNAME_TAGS}" ;;
        dev|release) echo "${BASE_TAGS},${LINKNAME_TAGS},${NAIVE_TAGS},with_musl" ;;
        windows)     echo "${BASE_TAGS},${LINKNAME_TAGS},${NAIVE_TAGS},with_purego" ;;
        docker)      echo "${BASE_TAGS},${NAIVE_TAGS},with_purego" ;;
        *)
            echo "build-tags.sh: unknown build profile '$1'" >&2
            return 1
            ;;
    esac
}

# Only the flags tied to the tags; callers add their own platform linking flags.
ldflags_for() {
    case "$1" in
        agent|test|dev|release|windows) flags="-w -s -checklinkname=0" ;;
        docker)                   flags="-w -s" ;;
        *)
            echo "build-tags.sh: unknown build profile '$1'" >&2
            return 1
            ;;
    esac
    release_tag=${SUI_RELEASE_TAG:-}
    if [ "${GITHUB_REF_TYPE:-}" = tag ]; then
        release_tag=${GITHUB_REF_NAME:-}
    elif [ -z "$release_tag" ] && [ "${GITHUB_REF_NAME:-}" = feature/multi-node ]; then
        release_tag=v1.6.10-multi-node.3
    fi
    if [ -n "$release_tag" ] &&
       printf '%s\n' "$release_tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+-[A-Za-z0-9]+(-[A-Za-z0-9]+)*\.[1-9][0-9]*$'; then
        flags="$flags -X github.com/alireza0/s-ui/config.releaseTag=$release_tag"
    fi
    printf '%s\n' "$flags"
}
