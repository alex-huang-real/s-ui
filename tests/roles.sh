#!/usr/bin/env bash
# Never run the real installer against the host. Load only function definitions
# with filesystem paths redirected and all service/network operations stubbed.
set -eo pipefail
cd "$(dirname "$0")/.."
sandbox=$(mktemp -d)
trap 'rm -rf -- "$sandbox"' EXIT
export TMPDIR="$sandbox"
root=$sandbox/root
repo=$PWD
assets=$sandbox/assets
mkdir -p "$root"/{usr/local/bin,usr/bin,etc/systemd/system,run} "$assets"/{s-ui,s-ui-agent}
for script in s-ui.sh install.sh; do
    tr -d '\r' < "$script" > "$sandbox/$script"
    bash -n "$sandbox/$script"
done
grep -q '^cur_dir=' "$sandbox/install.sh"
parser() (
    source <(sed '/^cur_dir=/,$d' "$sandbox/install.sh")
    echo "$role $release_tag"
)
tag=v1.6.10-multi-node.4
[[ $(parser "$tag") == "all $tag" ]]
[[ $(parser --role legacy "$tag") == "legacy $tag" ]]
[[ $(parser --role agent "$tag") == "agent $tag" ]]
[[ $(parser "$tag" --role all) == "all $tag" ]]
if parser --role invalid "$tag" || parser latest; then exit 1; fi
sed -i "s/^readonly bundled_release=''$/readonly bundled_release='$tag'/" "$sandbox/install.sh"
[[ $(parser --role controller) == "controller $tag" ]]
redirect() {
    sed 's|/usr/local/|$root/usr/local/|g;s|/usr/bin/s-ui|$root/usr/bin/s-ui|g;s|/etc/|$root/etc/|g;s|/run/s-ui-|$root/run/s-ui-|g'
}
source <(sed -n '/^verify_checksum()/,/^echo -e /{ /^echo -e /!p; }' "$sandbox/install.sh" | redirect)
source <(sed -n '/^role_stopped()/,/^show_usage()/{ /^show_usage()/!p; }' "$sandbox/s-ui.sh" | redirect)
init_system=systemd
source <(grep '^readonly SUI_RELEASE_' "$sandbox/s-ui.sh")
arch(){ echo amd64; }
t(){ echo "$1"; }
id(){ return 0; }
flock(){ return 0; }
systemctl(){
    case $1 in
        show)
            if [[ $2 == s-ui-agent.service || $2 == s-ui-node-agent.service ]]; then echo "${mock_state:-inactive}"; else echo inactive; fi ;;
        cat) return 1 ;;
        daemon-reload|enable) echo "$*" >> "$root/events" ;;
        *) return 1 ;;
    esac
}
fetch(){ cp "$assets/${1##*/}" "$2"; }
install_base(){ :; }
prepare_services(){ echo legacy >> "$root/events"; }
config_after_install(){ :; }
s-ui(){ :; }
run_install() (role=$1; install_s-ui "$tag")
fail_if_ok(){ if "$@"; then echo "unexpected success $*" >&2; exit 1; fi; }

cd "$assets"
cp "$sandbox/s-ui.sh" s-ui/
cp "$sandbox/s-ui.sh" s-ui-agent/
tr -d '\r' < "$repo/s-ui.service" > s-ui/s-ui.service
cp "$repo"/cmd/node-agent/{s-ui-agent.service,agent.env.example} s-ui-agent/
printf '#!/bin/bash\necho "S-UI Agent 1.6.10"\necho "S-UI Release %s"\n' "$tag" > s-ui-agent/s-ui-agent
printf '#!/bin/bash\necho "S-UI Release %s"\n' "$tag" > s-ui/sui
tar czf s-ui-linux-amd64.tar.gz s-ui
sha256sum *.tar.gz > SHA256SUMS
fail_if_ok run_install all
[[ ! -e $root/usr/local/s-ui ]]
run_install legacy
grep -qx legacy "$root/events"
! grep -q SUI_MODE "$root/etc/systemd/system/s-ui.service" || exit 1
mv "$root/usr/local/s-ui" "$root/legacy"
mv "$root/etc/systemd/system/s-ui.service" "$root/legacy/unit"
tar czf s-ui-agent-linux-amd64.tar.gz s-ui-agent
sha256sum *.tar.gz > SHA256SUMS
bin=$root/usr/local/bin/s-ui-agent
printf 'bad' >> s-ui-agent-linux-amd64.tar.gz
fail_if_ok run_install agent
[[ ! -e $bin ]]
sed -i 's/multi-node.4/multi-node.3/' s-ui-agent/s-ui-agent
tar czf s-ui-agent-linux-amd64.tar.gz s-ui-agent
sha256sum *.tar.gz > SHA256SUMS
fail_if_ok run_install all
[[ ! -e $bin && ! -e $root/usr/local/s-ui ]]
sed -i 's/multi-node.3/multi-node.4/' s-ui-agent/s-ui-agent
tar czf s-ui-agent-linux-amd64.tar.gz s-ui-agent
sha256sum *.tar.gz > SHA256SUMS
run_install agent
[[ -x $bin && ! -e $root/usr/local/s-ui ]]
run_install all
run_install controller
grep -qx Environment=SUI_MODE=controller "$root/etc/systemd/system/s-ui.service"
cp "$root/legacy/unit" "$root/etc/systemd/system/s-ui.service"
run_install controller
cmp "$root/legacy/unit" "$root/etc/systemd/system/s-ui.service"
[[ -x $bin && ! -f $root/etc/s-ui-agent/agent.env ]]
[[ $(grep -c '^legacy$' "$root/events") == 1 ]]
echo custom > "$root/etc/systemd/system/s-ui-agent.service"
echo existing > "$root/etc/s-ui-agent/agent.env"
printf '#!/bin/bash\necho previous\n' > "$bin"
mock_state=active
fail_if_ok run_install agent
[[ $("$bin") == previous ]]
mock_state=inactive
run_install agent
run_install agent
[[ $("$bin.previous") == previous ]]
grep -qx custom "$root/etc/systemd/system/s-ui-agent.service"
grep -qx existing "$root/etc/s-ui-agent/agent.env"
mock_state=active
fail_if_ok role_command agent rollback
mock_state=inactive
role_command agent rollback
[[ $("$bin") == previous ]]
panel=$root/usr/local/s-ui/sui
printf '#!/bin/bash\necho old\n' > "$panel.previous"
echo ledger > "$root/usr/local/s-ui/test.db"
fail_if_ok role_command controller rollback
mock_state=active
fail_if_ok role_command controller rollback --legacy-verified
mock_state=inactive
role_command controller rollback --legacy-verified
[[ $("$panel") == old && $(cat "$root/usr/local/s-ui/test.db") == ledger ]]
printf '#!/bin/bash\necho "sing-box version fixture"\n' > "$sandbox/kernel"
fail_if_ok role_command sing-box update "$sandbox/kernel" "$(printf '%064d' 0)"
[[ ! -e $root/usr/local/bin/sing-box ]]
role_command sing-box update "$sandbox/kernel" "$(sha256sum "$sandbox/kernel" | cut -d' ' -f1)"
cmp "$sandbox/kernel" "$root/usr/local/bin/sing-box"
# Exercise the manager/installer boundary without running the real installer.
curl(){
    local output
    while (( $# > 1 )); do
        if [[ $1 == -o ]]; then output=$2; shift; fi
        shift
    done
    case $1 in
        */SHA256SUMS) cat "$assets/SHA256SUMS" ;;
        */install.sh) cp "$assets/install.sh" "$output" ;;
        *) return 1 ;;
    esac
}
export root
printf "readonly SUI_RELEASE_REPOSITORY='%s'\\nreadonly bundled_release='%s'\\n" "$SUI_RELEASE_REPOSITORY" "$tag" > install.sh
echo 'echo "$*" > "$root/invoked"' >> install.sh
fail_if_ok role_command agent update "$tag"
[[ ! -e $root/invoked ]]
sha256sum install.sh > SHA256SUMS
role_command agent update "$tag"
grep -qx "$tag --role agent" "$root/invoked"
echo modified >> install.sh
fail_if_ok role_command controller update "$tag"
grep -qx "$tag --role agent" "$root/invoked"
echo 'Role installation and rollback tests passed'
