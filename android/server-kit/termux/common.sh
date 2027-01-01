#!/data/data/com.termux/files/usr/bin/sh
# Source this file from a Termux app terminal, never from adb shell or run-as.
require_termux_session() {
    case "${PREFIX:-}" in
        */com.termux/files/usr) ;;
        *) printf '%s\n' 'Use an ordinary Termux app terminal.' >&2; return 1 ;;
    esac
    seraph_uid=$(id -u)
    if [ "$seraph_uid" -lt 10000 ] || [ "$(stat -c %u "$PREFIX")" != "$seraph_uid" ]; then
        printf '%s\n' 'The Termux prefix and session must belong to the same app UID.' >&2
        return 1
    fi
    seraph_context=$(tr -d '\000' < /proc/self/attr/current)
    case "$seraph_context" in
        u:r:untrusted_app*:s0*) ;;
        *) printf '%s\n' 'Use Termux itself: root, shell and runas_app SELinux domains cannot run the service.' >&2; return 1 ;;
    esac
}
