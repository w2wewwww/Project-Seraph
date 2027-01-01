#!/system/bin/sh

MODDIR=${0%/*}
STATE=/data/adb/seraph/native-host
[ "$(id -u)" = 0 ] && [ ! -L "$STATE" ] && [ ! -L "$MODDIR" ] || exit 1
mkdir -p "$STATE" && chown 0:0 "$STATE" && chmod 700 "$STATE" || exit 1
[ -f "$MODDIR/host.sh" ] && [ ! -L "$MODDIR/host.sh" ] && [ -x "$MODDIR/host.sh" ] || exit 1

# Share the controller's stable flock inode during boot publication. Never
# unlink it: that would split controllers across independent locks.
control_lock="$STATE/control.lockfile"
[ ! -L "$control_lock" ] && { [ ! -e "$control_lock" ] || [ -f "$control_lock" ]; } || exit 1
exec 9>>"$control_lock" || exit 1
chown 0:0 "$control_lock" && chmod 600 "$control_lock" || exit 1
lock_tries=0
while ! flock -n 9 9>&9; do
    lock_tries=$((lock_tries+1))
    [ "$lock_tries" -lt 60 ] || { printf '%s\n' 'native host bootstrap control lock timeout' >> "$STATE/host.log"; exit 1; }
    sleep 1
done
if [ -e "$STATE/host.pid" ] || [ -L "$STATE/host.pid" ]; then
    [ -f "$STATE/host.pid" ] && [ ! -L "$STATE/host.pid" ] && [ "$(stat -c '%u:%g:%a' "$STATE/host.pid")" = '0:0:600' ] || exit 1
    old_pid=$(cat "$STATE/host.pid")
    case "$old_pid" in ''|*[!0-9]*) exit 1;; esac
    if [ -e "/proc/$old_pid/exe" ] && tr '\000' '\n' < "/proc/$old_pid/cmdline" | grep -F -x -- "$MODDIR/host.sh" >/dev/null; then
        # A replaced script is not the running shell's version. Never launch a
        # second host or kill a host whose cgroup/boot/start-time is unverified.
        "$MODDIR/host.sh" "$MODDIR" "$STATE" --check-host && exit 0
        printf '%s\n' 'existing native host identity invalid; reboot required' >> "$STATE/host.log"
        exit 1
    fi
    rm -f "$STATE/host.pid" "$STATE/host.identity" "$STATE/host.process" || exit 1
fi

# A missing/stale pid file must not create a second control loop alongside an
# orphaned shell. Its loaded version cannot be proven; preserve it for STOP or
# reboot rather than racing two workers over the same request files.
for host_proc in /proc/[0-9]*/cmdline; do
    if tr '\000' '\n' < "$host_proc" 2>/dev/null | grep -F -x -- "$MODDIR/host.sh" >/dev/null &&
       tr '\000' '\n' < "$host_proc" 2>/dev/null | grep -F -x -- "$STATE" >/dev/null; then
        printf '%s\n' 'unrecorded native host exists; reboot required' >> "$STATE/host.log"
        exit 1
    fi
done
( exec 9>&-; exec nohup "$MODDIR/host.sh" "$MODDIR" "$STATE" ) >> "$STATE/host.log" 2>&1 </dev/null &
host_pid=$!
pid_tmp="$STATE/host.pid.boot-new"
[ ! -L "$pid_tmp" ] && [ ! -L "$STATE/host.pid" ] || exit 1
printf '%s\n' "$host_pid" > "$pid_tmp" && chown 0:0 "$pid_tmp" && chmod 600 "$pid_tmp" && mv -f "$pid_tmp" "$STATE/host.pid" || exit 1
tries=0
while [ "$tries" -lt 50 ]; do
    if "$MODDIR/host.sh" "$MODDIR" "$STATE" --check-host; then exit 0; fi
    [ -e "/proc/$host_pid/exe" ] || break
    tries=$((tries+1)); sleep 0.1
done
printf '%s\n' 'native host did not publish a verified boot identity' >> "$STATE/host.log"
exit 1
