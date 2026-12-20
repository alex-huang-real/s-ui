#!/bin/bash

red='\033[0;31m'
green='\033[0;32m'
yellow='\033[0;33m'
plain='\033[0m'
readonly SUI_RELEASE_REPOSITORY='alex-huang-real/s-ui'
readonly SUI_RELEASE_TAG_PATTERN='^v[0-9]+\.[0-9]+\.[0-9]+-[A-Za-z0-9]+(-[A-Za-z0-9]+)*\.[1-9][0-9]*$'

function LOGD() {
    echo -e "${yellow}[DEG] $* ${plain}"
}

function LOGE() {
    echo -e "${red}[ERR] $* ${plain}"
}

function LOGI() {
    echo -e "${green}[INF] $* ${plain}"
}

[[ $EUID -ne 0 ]] && LOGE "ERROR: You must be root to run this script! \n" && exit 1

if [[ -f /etc/os-release ]]; then
    source /etc/os-release
    release=$ID
elif [[ -f /usr/lib/os-release ]]; then
    source /usr/lib/os-release
    release=$ID
else
    echo "Failed to check the system OS, please contact the author!" >&2
    exit 1
fi

echo "The OS release is: $release"

# Detect the init system (systemd vs OpenRC used by Alpine)
if [[ "$release" == "alpine" ]]; then
    init_system="openrc"
elif command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
    init_system="systemd"
elif command -v rc-service >/dev/null 2>&1; then
    init_system="openrc"
else
    init_system="systemd"
fi

# Service wrappers so the menu works on both systemd and OpenRC (Alpine).
svc_start()   { if [[ "${init_system}" == "openrc" ]]; then rc-service "$1" start; else systemctl start "$1"; fi; }
svc_stop()    { if [[ "${init_system}" == "openrc" ]]; then rc-service "$1" stop; else systemctl stop "$1"; fi; }
svc_restart() { if [[ "${init_system}" == "openrc" ]]; then rc-service "$1" restart; else systemctl restart "$1"; fi; }
svc_status()  { if [[ "${init_system}" == "openrc" ]]; then rc-service "$1" status; else systemctl status "$1" -l; fi; }
svc_enable()  { if [[ "${init_system}" == "openrc" ]]; then rc-update add "$1" default; else systemctl enable "$1"; fi; }
svc_disable() { if [[ "${init_system}" == "openrc" ]]; then rc-update del "$1" default; else systemctl disable "$1"; fi; }
svc_log()     { if [[ "${init_system}" == "openrc" ]]; then tail -n 200 -f "/var/log/${1}.log"; else journalctl -u "$1".service -e --no-pager -f; fi; }

confirm() {
    if [[ $# > 1 ]]; then
        echo && read -p "$1 [Default$2]: " temp
        if [[ x"${temp}" == x"" ]]; then
            temp=$2
        fi
    else
        read -p "$1 [y/n]: " temp
    fi
    if [[ x"${temp}" == x"y" || x"${temp}" == x"Y" ]]; then
        return 0
    else
        return 1
    fi
}

# wait_status polls the service for up to ten seconds until check_status
# returns the wanted code (0 running, 1 stopped). A single look after two
# seconds reported a failure for a service that was only slow to come up.
wait_status() {
    for _ in 1 2 3 4 5; do
        sleep 2
        check_status "$1"
        if [[ $? == "$2" ]]; then
            return 0
        fi
    done
    return 1
}

before_show_menu() {
    echo && echo -n -e "${yellow}Press enter to return to the main menu: ${plain}" && read temp
    show_menu
}

# GitHub's /latest endpoint omits the prereleases built by the release workflow.
# Read the fork's release list and sort the custom tags by version and revision.
latest_tag() {
    local page=1 releases count selected tag tags= current channel=multi-node
    if [[ -x /usr/local/s-ui/sui ]]; then
        current=$(/usr/local/s-ui/sui -v | awk '$1=="S-UI" && $2=="Release" {print $3;exit}')
        if [[ "$current" =~ $SUI_RELEASE_TAG_PATTERN ]]; then
            channel=${current#*-}
            channel=${channel%.*}
        elif [[ -z "$current" ]]; then
            channel=subtoken
        else
            echo "Cannot identify installed update channel." >&2
            return 1
        fi
    fi
    command -v jq >/dev/null 2>&1 || {
        echo "找不到 jq，无法读取 $SUI_RELEASE_REPOSITORY 的定制版 Release。请先安装 jq。" >&2
        return 1
    }
    while :; do
        if ! releases=$(curl -q -fsS --proto '=https' --connect-timeout 10 --max-time 30 \
            "https://api.github.com/repos/$SUI_RELEASE_REPOSITORY/releases?per_page=100&page=$page") ||
           ! count=$(jq -er 'if type == "array" then length else error("expected a release list") end' <<< "$releases") ||
           ! selected=$(jq -r --arg pattern "$SUI_RELEASE_TAG_PATTERN" '
                .[] | select(.draft == false and (.published_at | type == "string" and length > 0))
                | .tag_name | select(type == "string") | select(test($pattern))
            ' <<< "$releases"); then
            echo "无法查询 $SUI_RELEASE_REPOSITORY 的定制版 Release，更新已中止。" >&2
            return 1
        fi
        tags="$tags"$'\n'"$selected"
        if (( count < 100 )); then break; fi
        page=$((page + 1))
    done
    if ! tag=$(jq -Rser --arg channel "$channel" '
        split("\n") | map(select((split("-") | .[1:] | join("-") | split(".")[0]) == $channel))
        | map({tag: ., version: (ltrimstr("v") | split("-\($channel).") | join(".") | split(".") | map(tonumber))})
        | max_by(.version) | .tag // empty
    ' <<< "$tags"); then
        echo "$SUI_RELEASE_REPOSITORY 未找到当前渠道 $channel 的已发布版本，更新已中止。" >&2
        return 1
    fi
    printf '%s\n' "$tag"
}

# A tag on the fork could accidentally point at an unmodified upstream commit.
# Reject scripts without this fork's source lock before running or installing them.
fetch_custom_script() {
    local tag=$1 name=$2 file=$3
    [[ "$tag" =~ $SUI_RELEASE_TAG_PATTERN ]] &&
        curl -q -fsS --proto '=https' --connect-timeout 10 --max-time 30 -o "$file" \
            "https://raw.githubusercontent.com/$SUI_RELEASE_REPOSITORY/refs/tags/$tag/$name" &&
        grep -Fqx "readonly SUI_RELEASE_REPOSITORY='$SUI_RELEASE_REPOSITORY'" "$file" &&
        bash -n "$file"
}

install_custom_release() {
    local tag=$1 installer rc
    installer=$(mktemp) || return 1
    if ! fetch_custom_script "$tag" install.sh "$installer"; then
        rm -f -- "$installer"
        echo "无法验证 $SUI_RELEASE_REPOSITORY 的 $tag 定制版安装脚本，更新已中止。" >&2
        return 1
    fi
    bash "$installer" "$tag"
    rc=$?
    rm -f -- "$installer"
    return $rc
}

install() {
    local tag
    tag=$(latest_tag) || return 1
    install_custom_release "$tag" || return 1
    if [[ $# == 0 ]]; then
        start
    else
        start 0
    fi
}

update() {
    local tag
    tag=$(latest_tag) || return 1
    if ! confirm "Install $SUI_RELEASE_REPOSITORY $tag?" "n"; then
        LOGE "Cancelled"
        if [[ $# == 0 ]]; then
            before_show_menu
        fi
        return 0
    fi
    install_custom_release "$tag" || return 1
    LOGI "Update is complete, Panel has automatically restarted "
    exit 0
}

custom_version() {
    echo "Enter a custom release tag (for example, v1.6.10-multi-node.1):"
    read panel_version

    if ! [[ "$panel_version" =~ $SUI_RELEASE_TAG_PATTERN ]]; then
        echo "Invalid custom release tag. Exiting." >&2
        return 1
    fi

    echo "Downloading and installing panel version $panel_version..."
    install_custom_release "$panel_version"
}

uninstall() {
    confirm "Are you sure you want to uninstall the panel?" "n"
    if [[ $? != 0 ]]; then
        if [[ $# == 0 ]]; then
            show_menu
        fi
        return 0
    fi
    if [[ "${init_system}" == "openrc" ]]; then
        rc-service s-ui stop
        rc-update del s-ui default
        rm /etc/init.d/s-ui -f
    else
        systemctl stop s-ui
        systemctl disable s-ui
        rm /etc/systemd/system/s-ui.service -f
        systemctl daemon-reload
        systemctl reset-failed
    fi
    rm /etc/s-ui/ -rf
    rm /usr/local/s-ui/ -rf

    echo ""
    echo -e "Uninstalled Successfully, If you want to remove this script, then after exiting the script run ${green}rm /usr/local/s-ui -f${plain} to delete it."
    echo ""

    if [[ $# == 0 ]]; then
        before_show_menu
    fi
}

reset_admin() {
    echo "It is not recommended to set admin's credentials to default!"
    confirm "Are you sure you want to reset admin's credentials to default ?" "n"
    if [[ $? == 0 ]]; then
        /usr/local/s-ui/sui admin -reset
    fi
    before_show_menu
}

set_admin() {
    read -r -p "Please set up your username:" config_account
    read -r -s -p "Please set up your password:" config_password
    echo
    if [[ -z "$config_account" || -z "$config_password" ]]; then
        LOGE "Username and password can not be empty."
    else
        /usr/local/s-ui/sui admin -username "${config_account}" -password "${config_password}"
    fi
    before_show_menu
}

view_admin() {
    /usr/local/s-ui/sui admin -show
    before_show_menu
}

reset_setting() {
    confirm "Are you sure you want to reset settings to default ?" "n"
    if [[ $? == 0 ]]; then
        /usr/local/s-ui/sui setting -reset
    fi
    before_show_menu
}

set_setting() {
    echo -e "Enter the ${yellow}panel port${plain} (leave blank for existing/default value):"
    read config_port
    echo -e "Enter the ${yellow}panel path${plain} (leave blank for existing/default value):"
    read config_path

    echo -e "Enter the ${yellow}subscription port${plain} (leave blank for existing/default value):"
    read config_subPort
    echo -e "Enter the ${yellow}subscription path${plain} (leave blank for existing/default value):" 
    read config_subPath

    echo -e "${yellow}Initializing, please wait...${plain}"
    params=""
    [ -z "$config_port" ] || params="$params -port $config_port"
    [ -z "$config_path" ] || params="$params -path $config_path"
    [ -z "$config_subPort" ] || params="$params -subPort $config_subPort"
    [ -z "$config_subPath" ] || params="$params -subPath $config_subPath"
    /usr/local/s-ui/sui setting ${params}
    before_show_menu
}

view_setting() {
    /usr/local/s-ui/sui setting -show
    view_uri
    before_show_menu
}

view_uri() {
    info=$(/usr/local/s-ui/sui uri)
    if [[ $? != 0 ]]; then
        LOGE "Get current uri error"
        before_show_menu
    fi
    LOGI "You may access the Panel with following URL(s):"
    echo -e "${green}${info}${plain}"
}

start() {
    check_status $1
    if [[ $? == 0 ]]; then
        echo ""
        LOGI -e "${1} is running, No need to start again, If you need to restart, please select restart"
    else
        svc_start $1
        if wait_status $1 0; then
            LOGI "${1} Started Successfully"
        else
            LOGE "Failed to start ${1} within 10 seconds, Please check the log information later"
        fi
    fi

    if [[ $# == 1 ]]; then
        before_show_menu
    fi
}

stop() {
    check_status $1
    if [[ $? == 1 ]]; then
        echo ""
        LOGI "${1} stopped, No need to stop again!"
    else
        svc_stop $1
        if wait_status $1 1; then
            LOGI "${1} stopped successfully"
        else
            LOGE "Failed to stop ${1} within 10 seconds, Please check the log information later"
        fi
    fi

    if [[ $# == 1 ]]; then
        before_show_menu
    fi
}

restart() {
    svc_restart $1
    if wait_status $1 0; then
        LOGI "${1} Restarted successfully"
    else
        LOGE "Failed to restart ${1} within 10 seconds, Please check the log information later"
    fi
    if [[ $# == 1 ]]; then
        before_show_menu
    fi
}

status() {
    svc_status s-ui
    if [[ $# == 0 ]]; then
        before_show_menu
    fi
}

enable() {
    svc_enable $1
    if [[ $? == 0 ]]; then
        LOGI "Set ${1} to boot automatically on startup successfully"
    else
        LOGE "Failed to set ${1} Autostart"
    fi

    if [[ $# == 1 ]]; then
        before_show_menu
    fi
}

disable() {
    svc_disable $1
    if [[ $? == 0 ]]; then
        LOGI "Autostart ${1} Cancelled successfully"
    else
        LOGE "Failed to cancel ${1} autostart"
    fi

    if [[ $# == 1 ]]; then
        before_show_menu
    fi
}

show_log() {
    svc_log $1
    if [[ $# == 1 ]]; then
        before_show_menu
    fi
}

update_shell() {
    # Certificate verification stays on: this file is about to be installed as
    # /usr/bin/s-ui and run as root.
    # The file comes from the latest release tag, not the floating main
    # branch, and it is staged in a temp file first: wget straight onto
    # /usr/bin/s-ui leaves a truncated root script behind when a transfer
    # dies halfway, and the rename is what makes the swap atomic.
    local tag tmp
    tag=$(latest_tag) || return 1
    tmp=$(mktemp /usr/bin/.s-ui.XXXXXX) || return 1
    if ! fetch_custom_script "$tag" s-ui.sh "$tmp"; then
        rm -f "$tmp"
        echo "无法验证 $SUI_RELEASE_REPOSITORY 的 $tag 管理脚本。" >&2
        return 1
    fi
    if ! chmod 755 "$tmp" || ! mv "$tmp" /usr/bin/s-ui; then
        rm -f "$tmp"
        LOGE "Failed to replace the management script."
        return 1
    fi
    LOGI "Upgrade script succeeded, Please rerun the script" && exit 0
}

check_status() {
    if [[ "${init_system}" == "openrc" ]]; then
        if [[ ! -f "/etc/init.d/$1" ]]; then
            return 2
        fi
        if rc-service "$1" status >/dev/null 2>&1; then
            return 0
        else
            return 1
        fi
    fi
    if [[ ! -f "/etc/systemd/system/$1.service" ]]; then
        return 2
    fi
    temp=$(systemctl status "$1" | grep Active | awk '{print $3}' | cut -d "(" -f2 | cut -d ")" -f1)
    if [[ x"${temp}" == x"running" ]]; then
        return 0
    else
        return 1
    fi
}

check_enabled() {
    if [[ "${init_system}" == "openrc" ]]; then
        if rc-update show default 2>/dev/null | grep -qw "$1"; then
            return 0
        else
            return 1
        fi
    fi
    temp=$(systemctl is-enabled $1)
    if [[ x"${temp}" == x"enabled" ]]; then
        return 0
    else
        return 1
    fi
}

check_uninstall() {
    check_status s-ui
    if [[ $? != 2 ]]; then
        echo ""
        LOGE "Panel is already installed, Please do not reinstall"
        if [[ $# == 0 ]]; then
            before_show_menu
        fi
        return 1
    else
        return 0
    fi
}

check_install() {
    check_status s-ui
    if [[ $? == 2 ]]; then
        echo ""
        LOGE "Please install the panel first"
        if [[ $# == 0 ]]; then
            before_show_menu
        fi
        return 1
    else
        return 0
    fi
}

show_status() {
    check_status $1
    case $? in
    0)
        echo -e "${1} state: ${green}Running${plain}"
        show_enable_status $1
        ;;
    1)
        echo -e "${1} state: ${yellow}Not Running${plain}"
        show_enable_status $1
        ;;
    2)
        echo -e "${1} state: ${red}Not Installed${plain}"
        ;;
    esac
}

show_enable_status() {
    check_enabled $1
    if [[ $? == 0 ]]; then
        echo -e "Start ${1} automatically: ${green}Yes${plain}"
    else
        echo -e "Start ${1} automatically: ${red}No${plain}"
    fi
}

check_s-ui_status() {
    count=$(ps -ef | grep "sui" | grep -v "grep" | wc -l)
    if [[ count -ne 0 ]]; then
        return 0
    else
        return 1
    fi
}

show_s-ui_status() {
    check_s-ui_status
    if [[ $? == 0 ]]; then
        echo -e "s-ui state: ${green}Running${plain}"
    else
        echo -e "s-ui state: ${red}Not Running${plain}"
    fi
}

bbr_menu() {
    echo -e "${green}\t1.${plain} Enable BBR"
    echo -e "${green}\t2.${plain} Disable BBR"
    echo -e "${green}\t0.${plain} Back to Main Menu"
    read -p "Choose an option: " choice
    case "$choice" in
    0)
        show_menu
        ;;
    1)
        enable_bbr
        ;;
    2)
        disable_bbr
        ;;
    *) echo "Invalid choice" ;;
    esac
}

disable_bbr() {
    if ! grep -q "net.core.default_qdisc=fq" /etc/sysctl.conf || ! grep -q "net.ipv4.tcp_congestion_control=bbr" /etc/sysctl.conf; then
        echo -e "${yellow}BBR is not currently enabled.${plain}"
        exit 0
    fi
    sed -i 's/net.core.default_qdisc=fq/net.core.default_qdisc=pfifo_fast/' /etc/sysctl.conf
    sed -i 's/net.ipv4.tcp_congestion_control=bbr/net.ipv4.tcp_congestion_control=cubic/' /etc/sysctl.conf
    sysctl -p
    if [[ $(sysctl net.ipv4.tcp_congestion_control | awk '{print $3}') == "cubic" ]]; then
        echo -e "${green}BBR has been replaced with CUBIC successfully.${plain}"
    else
        echo -e "${red}Failed to replace BBR with CUBIC. Please check your system configuration.${plain}"
    fi
}

enable_bbr() {
    if grep -q "net.core.default_qdisc=fq" /etc/sysctl.conf && grep -q "net.ipv4.tcp_congestion_control=bbr" /etc/sysctl.conf; then
        echo -e "${green}BBR is already enabled!${plain}"
        exit 0
    fi
    case "${release}" in
    ubuntu | debian | armbian)
        apt-get update && apt-get install -yqq --no-install-recommends ca-certificates
        ;;
    centos | almalinux | rocky | oracle)
        yum -y update && yum -y install ca-certificates
        ;;
    fedora | rhel)
        dnf -y update && dnf -y install ca-certificates
        ;;
    arch | manjaro | parch)
        pacman -Sy --noconfirm ca-certificates
        ;;
    alpine)
        apk update && apk add --no-cache ca-certificates
        ;;
    *)
        echo -e "${red}Unsupported operating system. Please check the script and install the necessary packages manually.${plain}\n"
        exit 1
        ;;
    esac
    echo "net.core.default_qdisc=fq" | tee -a /etc/sysctl.conf
    echo "net.ipv4.tcp_congestion_control=bbr" | tee -a /etc/sysctl.conf
    sysctl -p
    if [[ $(sysctl net.ipv4.tcp_congestion_control | awk '{print $3}') == "bbr" ]]; then
        echo -e "${green}BBR has been enabled successfully.${plain}"
    else
        echo -e "${red}Failed to enable BBR. Please check your system configuration.${plain}"
    fi
}

install_acme() {
    cd ~
    LOGI "install acme..."
    curl https://get.acme.sh | sh
    if [ $? -ne 0 ]; then
        LOGE "install acme failed"
        return 1
    else
        LOGI "install acme succeed"
    fi
    return 0
}

# secure_cert_files makes a certificate directory readable by its owner only.
# These files were chmod 755, which left the private key world readable on a
# multi-user host -- anyone able to read it can impersonate the panel.
secure_cert_files() {
    local dir="$1"
    [ -n "$dir" ] && [ -d "$dir" ] || return 0
    chmod 700 "$dir"
    find "$dir" -type f -name '*.pem' -exec chmod 600 {} +
    find "$dir" -type f ! -name '*.pem' -exec chmod 644 {} +
}

ssl_cert_issue_main() {
    echo -e "${green}\t1.${plain} Get SSL"
    echo -e "${green}\t2.${plain} Revoke"
    echo -e "${green}\t3.${plain} Force Renew"
    echo -e "${green}\t4.${plain} Self-signed Certificate"
    read -p "Choose an option: " choice
    case "$choice" in
        1) ssl_cert_issue ;;
        2) 
            local domain=""
            read -p "Please enter your domain name to revoke the certificate: " domain
            ~/.acme.sh/acme.sh --revoke -d ${domain}
            LOGI "Certificate revoked"
            ;;
        3)
            local domain=""
            read -p "Please enter your domain name to forcefully renew an SSL certificate: " domain
            ~/.acme.sh/acme.sh --renew -d ${domain} --force ;;
        4)
            generate_self_signed_cert
            ;;
        *) echo "Invalid choice" ;;
    esac
}

ssl_cert_issue() {
    if ! command -v ~/.acme.sh/acme.sh &>/dev/null; then
        echo "acme.sh could not be found. we will install it"
        install_acme
        if [ $? -ne 0 ]; then
            LOGE "install acme failed, please check logs"
            exit 1
        fi
    fi
    case "${release}" in
    ubuntu | debian | armbian)
        apt update && apt install socat -y
        ;;
    centos | almalinux | rocky | oracle)
        yum -y update && yum -y install socat
        ;;
    fedora | rhel)
        dnf -y update && dnf -y install socat
        ;;
    arch | manjaro | parch)
        pacman -Sy --noconfirm socat
        ;;
    alpine)
        apk update && apk add --no-cache socat
        ;;
    *)
        echo -e "${red}Unsupported operating system. Please check the script and install the necessary packages manually.${plain}\n"
        exit 1
        ;;
    esac
    if [ $? -ne 0 ]; then
        LOGE "install socat failed, please check logs"
        exit 1
    else
        LOGI "install socat succeed..."
    fi

    local domain=""
    read -p "Please enter your domain name:" domain
    LOGD "your domain is:${domain},check it..."
    local currentCert=$(~/.acme.sh/acme.sh --list | tail -1 | awk '{print $1}')

    if [ ${currentCert} == ${domain} ]; then
        local certInfo=$(~/.acme.sh/acme.sh --list)
        LOGE "system already has certs here,can not issue again,current certs details:"
        LOGI "$certInfo"
        exit 1
    else
        LOGI "your domain is ready for issuing cert now..."
    fi

    certPath="/root/cert/${domain}"
    if [ ! -d "$certPath" ]; then
        mkdir -p "$certPath"
    else
        rm -rf "$certPath"
        mkdir -p "$certPath"
    fi

    local WebPort=80
    read -r -p "please choose which port do you use,default will be 80 port:" WebPort
    # A non-numeric answer used to make the arithmetic comparison an error and
    # then be passed to acme.sh anyway. Anything that is not a port falls back.
    if ! [[ "${WebPort}" =~ ^[0-9]+$ ]] || [ "${WebPort}" -lt 1 ] || [ "${WebPort}" -gt 65535 ]; then
        LOGE "your input ${WebPort} is invalid,will use default port"
        WebPort=80
    fi
    LOGI "will use port:${WebPort} to issue certs,please make sure this port is open..."
    ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt
    ~/.acme.sh/acme.sh --issue -d ${domain} --standalone --httpport ${WebPort}
    if [ $? -ne 0 ]; then
        LOGE "issue certs failed,please check logs"
        # Guarded: with domain empty this expanded to ~/.acme.sh/ and took the
        # whole acme.sh installation, including every other certificate.
        [ -n "${domain}" ] && rm -rf ~/.acme.sh/"${domain}"
        exit 1
    else
        LOGE "issue certs succeed,installing certs..."
    fi
    ~/.acme.sh/acme.sh --installcert -d ${domain} \
        --key-file /root/cert/${domain}/privkey.pem \
        --fullchain-file /root/cert/${domain}/fullchain.pem

    if [ $? -ne 0 ]; then
        LOGE "install certs failed,exit"
        [ -n "${domain}" ] && rm -rf ~/.acme.sh/"${domain}"
        exit 1
    else
        LOGI "install certs succeed,enable auto renew..."
    fi

    ~/.acme.sh/acme.sh --upgrade --auto-upgrade
    if [ $? -ne 0 ]; then
        LOGE "auto renew failed, certs details:"
        ls -lah cert/*
        secure_cert_files "$certPath"
        exit 1
    else
        LOGI "auto renew succeed, certs details:"
        ls -lah cert/*
        secure_cert_files "$certPath"
    fi
}

ssl_cert_issue_CF() {
    echo -E ""
    LOGD "******Instructions for use******"
    echo "1) New certificate from Cloudflare"
    echo "2) Force renew existing Certificates"
    echo "3) Back to Menu"
    read -p "Enter your choice [1-3]: " choice

    certPath="/root/cert-CF"

    case $choice in
        1|2)
            force_flag=""
            if [ "$choice" -eq 2 ]; then
                force_flag="--force"
                echo "Forcing SSL certificate reissuance..."
            else
                echo "Starting SSL certificate issuance..."
            fi
            
            LOGD "******Instructions for use******"
            LOGI "This Acme script requires the following data:"
            LOGI "1.Cloudflare credentials, either of:"
            LOGI "   a) An API Token scoped to Zone:DNS:Edit (recommended)"
            LOGI "   b) The account e-mail and the Global API Key (full account access)"
            LOGI "2.The domain name that has been resolved DNS to the current server by Cloudflare"
            LOGI "3.The script applies for a certificate. The default installation path is /root/cert "
            confirm "Confirmed?[y/n]" "y"
            if [ $? -eq 0 ]; then
                if ! command -v ~/.acme.sh/acme.sh &>/dev/null; then
                    echo "acme.sh could not be found. Installing..."
                    install_acme
                    if [ $? -ne 0 ]; then
                        LOGE "Install acme failed, please check logs"
                        exit 1
                    fi
                fi

                CF_Domain=""
                if [ ! -d "$certPath" ]; then
                    mkdir -p $certPath
                else
                    rm -rf $certPath
                    mkdir -p $certPath
                fi

                LOGD "Please set a domain name:"
                read -p "Input your domain here: " CF_Domain
                LOGD "Your domain name is set to: ${CF_Domain}"

                CF_Token=""
                CF_Account_ID=""
                CF_GlobalKey=""
                CF_AccountEmail=""
                LOGD "Choose the Cloudflare authentication method:"
                echo -e "${green}\t1.${plain} API Token, scoped to Zone:DNS:Edit (*recommended*)"
                echo -e "${green}\t2.${plain} Global API Key + account e-mail (full account access)"
                read -p "Enter your choice [1-2, default 1]: " cf_auth
                cf_auth=${cf_auth:-1}

                if [[ "${cf_auth}" == "2" ]]; then
                    LOGD "Please set the Global API Key:"
                    read -r -s -p "Input your key here: " CF_GlobalKey
                    echo ""
                    if [[ -z "${CF_GlobalKey}" ]]; then
                        LOGE "Global API Key cannot be empty, script exiting..."
                        exit 1
                    fi

                    LOGD "Please set up registered email:"
                    read -p "Input your email here: " CF_AccountEmail
                    if [[ -z "${CF_AccountEmail}" ]]; then
                        LOGE "Registered email cannot be empty, script exiting..."
                        exit 1
                    fi
                    LOGD "Your registered email address is: ${CF_AccountEmail}"
                else
                    LOGD "Please set the API Token:"
                    read -r -s -p "Input your token here: " CF_Token
                    echo ""
                    if [[ -z "${CF_Token}" ]]; then
                        LOGE "API Token cannot be empty, script exiting..."
                        exit 1
                    fi

                    LOGD "Please set the Account ID (optional, press enter to skip):"
                    read -p "Input your account id here: " CF_Account_ID
                fi

                ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt
                if [ $? -ne 0 ]; then
                    LOGE "Default CA, Let's Encrypt failed, script exiting..."
                    exit 1
                fi

                # Export only the chosen pair; a leftover of the other method in
                # the environment would make acme.sh pick the wrong credentials.
                if [[ "${cf_auth}" == "2" ]]; then
                    unset CF_Token CF_Account_ID
                    export CF_Key="${CF_GlobalKey}"
                    export CF_Email="${CF_AccountEmail}"
                else
                    unset CF_Key CF_Email
                    export CF_Token="${CF_Token}"
                    if [[ -n "${CF_Account_ID}" ]]; then
                        export CF_Account_ID="${CF_Account_ID}"
                    else
                        unset CF_Account_ID
                    fi
                fi

                ~/.acme.sh/acme.sh --issue --dns dns_cf -d ${CF_Domain} -d *.${CF_Domain} $force_flag --log
                if [ $? -ne 0 ]; then
                    LOGE "Certificate issuance failed, script exiting..."
                    exit 1
                else
                    LOGI "Certificate issued Successfully, Installing..."
                fi

                mkdir -p ${certPath}/${CF_Domain}
                if [ $? -ne 0 ]; then
                    LOGE "Failed to create directory: ${certPath}/${CF_Domain}"
                    exit 1
                fi

                ~/.acme.sh/acme.sh --installcert -d ${CF_Domain} -d *.${CF_Domain} \
                    --fullchain-file ${certPath}/${CF_Domain}/fullchain.pem \
                    --key-file ${certPath}/${CF_Domain}/privkey.pem

                if [ $? -ne 0 ]; then
                    LOGE "Certificate installation failed, script exiting..."
                    exit 1
                else
                    LOGI "Certificate installed Successfully, Turning on automatic updates..."
                fi

                ~/.acme.sh/acme.sh --upgrade --auto-upgrade
                if [ $? -ne 0 ]; then
                    LOGE "Auto update setup failed, script exiting..."
                    exit 1
                else
                    LOGI "The certificate is installed and auto-renewal is turned on."
                    ls -lah ${certPath}/${CF_Domain}
                    secure_cert_files "${certPath}/${CF_Domain}"
                fi
            fi
            show_menu
            ;;
        3)
            echo "Exiting..."
            show_menu
            ;;
        *)
            echo "Invalid choice, please select again."
            show_menu
            ;;
    esac
}

generate_self_signed_cert() {
    cert_dir="/etc/sing-box"
    mkdir -p "$cert_dir"
    LOGI "Choose certificate type:"
    echo -e "${green}\t1.${plain} Ed25519 (*recommended*)"
    echo -e "${green}\t2.${plain} RSA 2048"
    echo -e "${green}\t3.${plain} RSA 4096"
    echo -e "${green}\t4.${plain} ECDSA prime256v1"
    echo -e "${green}\t5.${plain} ECDSA secp384r1"
    read -p "Enter your choice [1-5, default 1]: " cert_type
    cert_type=${cert_type:-1}

    case "$cert_type" in
        1)
            algo="ed25519"
            key_opt="-newkey ed25519"
            ;;
        2)
            algo="rsa"
            key_opt="-newkey rsa:2048"
            ;;
        3)
            algo="rsa"
            key_opt="-newkey rsa:4096"
            ;;
        4)
            algo="ecdsa"
            key_opt="-newkey ec -pkeyopt ec_paramgen_curve:prime256v1"
            ;;
        5)
            algo="ecdsa"
            key_opt="-newkey ec -pkeyopt ec_paramgen_curve:secp384r1"
            ;;
        *)
            algo="ed25519"
            key_opt="-newkey ed25519"
            ;;
    esac

    LOGI "Generating self-signed certificate ($algo)..."
    sudo openssl req -x509 -nodes -days 3650 $key_opt \
        -keyout "${cert_dir}/self.key" \
        -out "${cert_dir}/self.crt" \
        -subj "/CN=myserver"
    if [[ $? -eq 0 ]]; then
        sudo chmod 600 "${cert_dir}/self."*
        LOGI "Self-signed certificate generated successfully!"
        LOGI "Certificate path: ${cert_dir}/self.crt"
        LOGI "Key path: ${cert_dir}/self.key"
    else
        LOGE "Failed to generate self-signed certificate."
    fi
    before_show_menu
}

# Role commands never start an old core by implicitly reverting a database.
role_stopped() {
    local name=$1 state
    if [[ $init_system == openrc ]]; then
        [[ -e /etc/init.d/$name ]] || return 0
        if rc-service "$name" status >/dev/null 2>&1; then
            echo "Drain and stop $name first." >&2
            return 1
        fi
        return 0
    fi
    state=$(systemctl show "$name.service" -p ActiveState --value) || return 1
    [[ $state == inactive || $state == failed ]] || {
        echo "Drain and stop $name first." >&2
        return 1
    }
}

# Replacement is staged on the same filesystem. Keep the current binary
# until the new copy is ready. The caller owns the role lock.
replace_offline() (
    local bin=$1 source=$2 stage
    [[ -f $source && ! -L $source && ! -L $bin ]] || return 1
    stage=$(mktemp -d "$(dirname "$bin")/.s-ui-swap.XXXXXXXX") || return 1
    trap 'rm -f -- "$stage/new" "$stage/old"; rmdir "$stage"' EXIT
    install -m 0755 "$source" "$stage/new" || return 1
    if [[ -n $3 ]]; then
        local digest
        digest=$(sha256sum "$stage/new") || return 1
        [[ ${digest%% *} == "$3" ]] && "$stage/new" version | grep -q '^sing-box version ' || return 1
    fi
    if [[ -f $bin ]]; then
        if cmp -s "$bin" "$stage/new"; then return 0; fi
        ln "$bin" "$stage/old" && mv -fT "$stage/old" "$bin.previous" || return 1
    fi
    mv -fT "$stage/new" "$bin" || return 1
    echo "Replaced $bin. Service remains stopped. Verify configuration before starting."
)

# Only execute the role installer attached to this release. A historical
# positional-only installer could otherwise install a panel on an agent.
role_installer() {
    local tag=$1 file=$2 base sums expected actual
    local -a args=(-q -fsSL --proto '=https' --proto-redir '=https' --connect-timeout 10 --max-time 60)
    [[ $tag =~ $SUI_RELEASE_TAG_PATTERN ]] || return 1
    base="https://github.com/$SUI_RELEASE_REPOSITORY/releases/download/$tag"
    sums=$(curl "${args[@]}" "$base/SHA256SUMS") || return 1
    expected=$(awk '$2=="install.sh" || $2=="*install.sh" {print $1}' <<< "$sums")
    [[ $expected =~ ^[a-f0-9]{64}$ ]] &&
        curl "${args[@]}" -o "$file" "$base/install.sh" &&
        actual=$(sha256sum "$file") && [[ ${actual%% *} == "$expected" ]] &&
        grep -Fqx "readonly bundled_release='$tag'" "$file" &&
        grep -Fqx "readonly SUI_RELEASE_REPOSITORY='$SUI_RELEASE_REPOSITORY'" "$file" &&
        bash -n "$file"
}

role_command() {
    local role=$1 action=$2 unit bin tag installer rc
    case "$role" in
        controller) unit=s-ui; bin=/usr/local/s-ui/sui ;;
        agent) unit=s-ui-agent; bin=/usr/local/bin/s-ui-agent ;;
        sing-box) unit=s-ui-agent; bin=/usr/local/bin/sing-box ;;
        *) return 2 ;;
    esac
    case "$action" in
        version)
            if [[ $role == sing-box ]]; then "$bin" version; else "$bin" -v; fi ;;
        start|restart|stop|enable|disable|log|status)
            [[ $role != sing-box && $# == 2 ]] || return 2
            if [[ $action != status && $action != log ]]; then
                exec 8>/run/s-ui-roles.lock && flock -n 8 || return 1
            fi
            "svc_$action" "$unit" ;;
        update)
            if [[ $role == sing-box ]]; then
                # Offline input from an operator-verified upstream build.
                [[ $# == 4 && $3 == /* && $4 =~ ^[a-f0-9]{64}$ ]] || return 2
                exec 8>/run/s-ui-roles.lock && flock -n 8 && role_stopped "$unit" || return 1
                replace_offline "$bin" "$3" "$4"
                return $?
            fi
            [[ -x $bin && $# -le 3 ]] || return 2
            tag=$3
            if [[ -z $tag ]]; then
                tag=$(latest_tag) || return 1
                confirm "Install $SUI_RELEASE_REPOSITORY $tag for $role?" "n" || return 1
            fi
            [[ $tag =~ $SUI_RELEASE_TAG_PATTERN ]] || return 2
            installer=$(mktemp) || return 1
            if ! role_installer "$tag" "$installer"; then
                rm -f -- "$installer"
                echo "Cannot verify role installer. Historical releases require the original panel installer." >&2
                return 1
            fi
            bash "$installer" "$tag" --role "$role"
            rc=$?
            rm -f -- "$installer"
            return "$rc" ;;
        rollback)
            exec 8>/run/s-ui-roles.lock && flock -n 8 || return 1
            if [[ $role == controller ]]; then
                [[ $# == 3 && $3 == --legacy-verified ]] || {
                    echo "Verify legacy ownership, compatible database, service mode and backup first. Then pass --legacy-verified." >&2
                    return 2
                }
                if [[ -e /usr/local/bin/s-ui-agent || -e /usr/local/bin/s-ui-node-agent ]]; then
                    role_stopped s-ui-agent || return 1
                    role_stopped s-ui-node-agent || return 1
                fi
                exec 9>/usr/local/s-ui/.s-ui-upgrade.lock && flock -n 9 || return 1
            else
                [[ $# == 2 ]] || return 2
            fi
            role_stopped "$unit" && replace_offline "$bin" "$bin.previous" ;;
        *) show_usage; return 2 ;;
    esac
}

show_usage() {
    echo "s-ui controller|agent status|start|stop|restart|enable|disable|log|version|update [TAG]"
    echo "s-ui controller rollback --legacy-verified | s-ui agent rollback"
    echo "s-ui sing-box version | update /absolute/path SHA256 | rollback"
    echo -e "S-UI Control Menu Usage"
    echo -e "------------------------------------------"
    echo -e "SUBCOMMANDS:" 
    echo -e "s-ui              - Admin Management Script"
    echo -e "s-ui start        - Start s-ui"
    echo -e "s-ui stop         - Stop s-ui"
    echo -e "s-ui restart      - Restart s-ui"
    echo -e "s-ui status       - Current Status of s-ui"
    echo -e "s-ui enable       - Enable Autostart on OS Startup"
    echo -e "s-ui disable      - Disable Autostart on OS Startup"
    echo -e "s-ui log          - Check s-ui Logs"
    echo -e "s-ui update       - Update"
    echo -e "s-ui install      - Install"
    echo -e "s-ui uninstall    - Uninstall"
    echo -e "s-ui help         - Control Menu Usage"
    echo -e "------------------------------------------"
}

show_menu() {
  echo -e "
  ${green}S-UI Admin Management Script ${plain}
————————————————————————————————
  ${green}0.${plain} Exit
————————————————————————————————
  ${green}1.${plain} Install
  ${green}2.${plain} Update
  ${green}3.${plain} Custom Version
  ${green}4.${plain} Uninstall
————————————————————————————————
  ${green}5.${plain} Reset admin credentials to default
  ${green}6.${plain} Set admin credentials
  ${green}7.${plain} View admin credentials
————————————————————————————————
  ${green}8.${plain} Reset Panel Settings
  ${green}9.${plain} Set Panel settings
  ${green}10.${plain} View Panel Settings
————————————————————————————————
  ${green}11.${plain} S-UI Start
  ${green}12.${plain} S-UI Stop
  ${green}13.${plain} S-UI Restart
  ${green}14.${plain} S-UI Check State
  ${green}15.${plain} S-UI Check Logs
  ${green}16.${plain} S-UI Enable Autostart
  ${green}17.${plain} S-UI Disable Autostart
————————————————————————————————
  ${green}18.${plain} Enable or Disable BBR
  ${green}19.${plain} SSL Certificate Management
  ${green}20.${plain} Cloudflare SSL Certificate
————————————————————————————————
 "
    show_status s-ui
    echo && read -p "Please enter your selection [0-20]: " num

    case "${num}" in
    0)
        exit 0
        ;;
    1)
        check_uninstall && install
        ;;
    2)
        check_install && update
        ;;
    3)
        check_install && custom_version
        ;;
    4)
        check_install && uninstall
        ;;
    5)
        check_install && reset_admin
        ;;
    6)
        check_install && set_admin
        ;;
    7)
        check_install && view_admin
        ;;
    8)
        check_install && reset_setting
        ;;
    9)
        check_install && set_setting
        ;;
    10)
        check_install && view_setting
        ;;
    11)
        check_install && start s-ui
        ;;
    12)
        check_install && stop s-ui
        ;;
    13)
        check_install && restart s-ui
        ;;
    14)
        check_install && status s-ui
        ;;
    15)
        check_install && show_log s-ui
        ;;
    16)
        check_install && enable s-ui
        ;;
    17)
        check_install && disable s-ui
        ;;
    18)
        bbr_menu
        ;;
    19)
        ssl_cert_issue_main
        ;;
    20)
        ssl_cert_issue_CF
        ;;
    *)
        LOGE "Please enter the correct number [0-20]"
        ;;
    esac
}

if [[ $# == 0 && -x /usr/local/bin/s-ui-agent && ! -x /usr/local/s-ui/sui ]]; then
    show_usage
    exit 0
fi

if [[ $# > 0 ]]; then
    case $1 in
    controller|agent|sing-box)
        role_command "$@"
        exit $?
        ;;
    "help") show_usage ;;
    "start")
        check_install 0 && start s-ui 0
        ;;
    "stop")
        check_install 0 && stop s-ui 0
        ;;
    "restart")
        check_install 0 && restart s-ui 0
        ;;
    "status")
        if [[ -x /usr/local/bin/s-ui-agent ]]; then
            rc=0
            if [[ -x /usr/local/s-ui/sui ]]; then svc_status s-ui || rc=$?; fi
            svc_status s-ui-agent || rc=$?
            exit "$rc"
        fi
        check_install 0 && status 0
        ;;
    "enable")
        check_install 0 && enable s-ui 0
        ;;
    "disable")
        check_install 0 && disable s-ui 0
        ;;
    "log")
        check_install 0 && show_log s-ui 0
        ;;
    "update")
        check_install 0 && update 0
        ;;
    "install")
        if [[ -x /usr/local/bin/s-ui-agent && ! -x /usr/local/s-ui/sui ]]; then
            echo "This host is an agent-only node. Use 's-ui agent update' to upgrade, or run 'install.sh TAG --role controller' explicitly to add the controller." >&2
            exit 1
        fi
        check_uninstall 0 && install 0
        ;;
    "uninstall")
        check_install 0 && uninstall 0
        ;;
    *) show_usage ;;
    esac
else
    show_menu
fi
