# Source this file from the directory containing the package-install executable.
_package_installer_executable="$PWD/package-install"
if [ ! -x "$_package_installer_executable" ]; then
    printf '%s\n' 'Open the installer directory before sourcing enable.sh.' >&2
    return 1
fi

install() {
    if [ "$#" -eq 1 ]; then
        case "$1" in
            -*) ;;
            *) "$_package_installer_executable" "$1"; return ;;
        esac
    fi
    command install "$@"
}
