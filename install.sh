#!/bin/sh
set -eu

release=v0.1.0
base_url="https://github.com/baiehclaca/package-installer/releases/download/$release"
root="$HOME/.local/share/package-installer"

case "$(uname -s):$(uname -m)" in
    Darwin:arm64) platform=macos-arm64 ;;
    Darwin:x86_64) platform=macos-amd64 ;;
    Linux:aarch64|Linux:arm64) platform=linux-arm64 ;;
    Linux:x86_64|Linux:amd64) platform=linux-amd64 ;;
    *) printf '%s\n' 'Package Installer requires x64 or ARM64 macOS or Linux.' >&2; exit 1 ;;
esac
asset="package-install-$platform"

umask 077
mkdir -p "$root"
staging=$(mktemp -d "$root/.setup.XXXXXX")
cleanup() {
    rm -f "$staging/SHA256SUMS" "$staging/package-install" "$staging/activate.sh"
    rmdir "$staging"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

curl -fsSL --retry 3 "$base_url/SHA256SUMS" -o "$staging/SHA256SUMS"
expected=$(awk -v asset="$asset" '$2 == asset { print $1 }' "$staging/SHA256SUMS")
if [ "${#expected}" -ne 64 ]; then
    printf 'Missing checksum for %s.\n' "$asset" >&2
    exit 1
fi

curl -fsSL --retry 3 "$base_url/$asset" -o "$staging/package-install"
if command -v sha256sum >/dev/null 2>&1; then
    actual=$(sha256sum < "$staging/package-install")
else
    actual=$(shasum -a 256 < "$staging/package-install")
fi
if [ "${actual%% *}" != "$expected" ]; then
    printf 'Checksum mismatch for %s.\n' "$asset" >&2
    exit 1
fi

chmod 0755 "$staging/package-install"
"$staging/package-install" --help >/dev/null
cat > "$staging/activate.sh" <<'ACTIVATE'
install() {
    case "$#" in
        0) "$HOME/.local/share/package-installer/package-install" --help; return ;;
        1)
            case "$1" in
                -h|--help) "$HOME/.local/share/package-installer/package-install" --help; return ;;
                -*) ;;
                *) "$HOME/.local/share/package-installer/package-install" "$1"; return ;;
            esac ;;
    esac
    command install "$@"
}
ACTIVATE
mv -f "$staging/package-install" "$root/package-install"
mv -f "$staging/activate.sh" "$root/activate.sh"

activate='. "$HOME/.local/share/package-installer/activate.sh"'
add_activation() {
    if [ ! -f "$1" ] || ! grep -Fqx "$activate" "$1"; then
        printf '\n%s\n' "$activate" >> "$1"
    fi
}

login_shell=${SHELL:-sh}
case "${login_shell##*/}" in
    zsh)
        add_activation "${ZDOTDIR:-$HOME}/.zshrc"
        ;;
    bash)
        add_activation "$HOME/.bashrc"
        login_profile="$HOME/.bash_profile"
        for profile in "$login_profile" "$HOME/.bash_login" "$HOME/.profile"; do
            if [ -f "$profile" ]; then
                login_profile="$profile"
                break
            fi
        done
        add_activation "$login_profile"
        ;;
    fish)
        fish_config="${XDG_CONFIG_HOME:-$HOME/.config}/fish/conf.d"
        mkdir -p "$fish_config"
        cat > "$fish_config/package-installer.fish" <<'FISH'
function install
    if test (count $argv) -eq 0
        "$HOME/.local/share/package-installer/package-install" --help
    else if test (count $argv) -eq 1; and not string match -q -- '-*' $argv[1]
        "$HOME/.local/share/package-installer/package-install" $argv[1]
    else
        command install $argv
    end
end
FISH
        ;;
    *)
        add_activation "$HOME/.profile"
        ;;
esac

printf '%s\n' 'Package Installer is ready. Open a new terminal to run install chrome.'
