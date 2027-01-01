#!/system/bin/sh

MODDIR=${1:-/data/adb/modules/seraph_native_host}
STATE=${2:-/data/adb/seraph/native-host}
APP=/data/user/0/org.seraph.manager
FILES=$APP/files
SERVER=$FILES/seraph-server
RUNTIME=$STATE/runtime
DROPUID=$MODDIR/dropuid
RECORDS=$STATE/processes
DATA=$SERVER/pg/data
LOGDIR=$SERVER/instance/log
CONFIG=$SERVER/instance/lilypad/config.android-test.yaml
STATUS=$SERVER/run/supervisor.json

log() { printf '%s %s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" >> "$STATE/host.log"; }
private_file() { [ -f "$1" ] && [ ! -L "$1" ] && [ "$(stat -c '%u:%g:%a' "$1" 2>/dev/null)" = '0:0:600' ]; }
write_private() {
    private_target=$1
    private_value=$2
    [ ! -L "$private_target" ] && [ ! -L "$private_target.tmp" ] || return 1
    printf '%s\n' "$private_value" > "$private_target.tmp" || return 1
    chown 0:0 "$private_target.tmp" && chmod 600 "$private_target.tmp" && mv -f "$private_target.tmp" "$private_target"
}
write_response() { write_private "$STATE/response" "$REQUEST_ID|$1|$2"; }
process_cgroup() { sed -n 's/^0:://p' "/proc/$1/cgroup" 2>/dev/null; }
host_cgroup_allowed() { case "$(process_cgroup "$1")" in /|/system/uid_0) return 0;; *) return 1;; esac; }
boot_id() { cat /proc/sys/kernel/random/boot_id; }
monotonic_ticks() { awk '{printf "%.0f\n", int($1*10)}' /proc/uptime; }
start_ticks() {
    # comm (field 2) may contain spaces or ')'; remove it before selecting field 22.
    sed 's/^.*) //' "/proc/$1/stat" 2>/dev/null | awk '{print $20}'
}
process_uid() { awk '/^Uid:/ {if ($2==$3 && $2==$4 && $2==$5) print $2}' "/proc/$1/status" 2>/dev/null; }
process_exe() { readlink "/proc/$1/exe" 2>/dev/null | sed 's/ (deleted)$//'; }
process_inode() { stat -L -c '%d:%i' "/proc/$1/exe" 2>/dev/null; }
process_argv0() { tr '\000' '\n' < "/proc/$1/cmdline" 2>/dev/null | head -n 1; }
process_running() {
    [ -e "/proc/$1/exe" ] || return 1
    case "$(sed 's/^.*) //' "/proc/$1/stat" 2>/dev/null | cut -d ' ' -f 1)" in ''|Z|X) return 1;; *) return 0;; esac
}
arg_pair() {
    tr '\000' '\n' < "/proc/$1/cmdline" 2>/dev/null | awk -v key="$2" -v value="$3" '
        pending {if ($0==value) matched++; pending=0}
        $0==key {count++; pending=1; next}
        $0=="-"key || index($0,key"=")==1 || index($0,"-"key"=")==1 || (key=="-D" && (index($0,key)==1 || $0=="--pgdata" || index($0,"--pgdata=")==1)) {bad=1}
        END {exit !(count==1 && matched==1 && !bad)}'
}
arg_present() { tr '\000' '\n' < "/proc/$1/cmdline" 2>/dev/null | grep -F -x -- "$2" >/dev/null; }
role_exe_allowed() {
    role=$1; exe=$2
    case "$role:$exe" in
        broker:"$RUNTIME/seraph-resource-daemon-android-arm64") return 0;;
        supervisor:/data/app/*/org.seraph.manager-*/lib/arm64/seraph-supervisor-android-arm64) return 0;;
        game:/data/app/*/org.seraph.manager-*/lib/arm64/lilypad-android-arm64) return 0;;
        admin:/data/app/*/org.seraph.manager-*/lib/arm64/seraph-admin-android-arm64) return 0;;
        postgres:/data/app/*/org.seraph.manager-*/lib/arm64/postgres) return 0;;
        *) return 1;;
    esac
}
deleted_apk_exe_allowed() {
    deleted_role=$1; deleted_pid=$2; deleted_exe=$3
    [ "$deleted_role" != broker ] || return 1
    case "$(readlink "/proc/$deleted_pid/exe" 2>/dev/null)" in *' (deleted)') ;; *) return 1;; esac
    # Android replaces both APK parent names on uninstall. Accept only this
    # exact layout, then recover package identity from the original argv[0].
    printf '%s\n' "$deleted_exe" | awk -F / 'NF==8 && $2=="data" && $3=="app" && $4 ~ /.+==deleted==$/ && $5 ~ /.+==deleted==$/ && $6=="lib" && $7=="arm64" {ok=1} END {exit !ok}' || return 1
    deleted_argv0=$(process_argv0 "$deleted_pid")
    role_exe_allowed "$deleted_role" "$deleted_argv0" || return 1
    [ "${deleted_exe##*/}" = "${deleted_argv0##*/}" ]
}
owned_process() {
    own_role=$1; own_pid=$2
    case "$own_pid" in ''|*[!0-9]*) return 1;; esac
    [ "$own_pid" -gt 1 ] && process_running "$own_pid" || return 1
    own_uid=$(process_uid "$own_pid")
    case "$own_uid" in ''|*[!0-9]*) return 1;; esac
    if [ "$own_role" = postgres ]; then
        [ "$own_uid" != 0 ] || return 1
        own_record="$RECORDS/postgres-$own_pid.identity"
        if private_file "$own_record"; then
            [ "$(cut -d '|' -f 4 "$own_record")" = "$own_uid" ] || return 1
        else
            [ -d "$FILES" ] && [ ! -L "$FILES" ] && [ "$(stat -c '%u' "$FILES")" = "$own_uid" ] || return 1
        fi
    else [ "$own_uid" = 0 ] || return 1; fi
    own_exe=$(process_exe "$own_pid")
    role_exe_allowed "$own_role" "$own_exe" || deleted_apk_exe_allowed "$own_role" "$own_pid" "$own_exe" || return 1
    case "$own_role" in
        postgres) arg_pair "$own_pid" -D "$DATA";;
        broker) arg_pair "$own_pid" -config "$STATE/resource-broker.json";;
        supervisor) arg_pair "$own_pid" -config "$CONFIG" && arg_pair "$own_pid" -status "$STATUS";;
        game|admin) arg_pair "$own_pid" -config "$CONFIG";;
        *) return 1;;
    esac
}
record_process() {
    record_role=$1; record_pid=$2
    owned_process "$record_role" "$record_pid" || return 1
    record_boot=$(boot_id); record_ticks=$(start_ticks "$record_pid")
    case "$record_ticks" in ''|*[!0-9]*) return 1;; esac
    record_uid=$(process_uid "$record_pid"); record_inode=$(process_inode "$record_pid")
    case "$record_inode" in ''|*[!0-9:]*|:*|*:|*:*:*) return 1;; esac
    record_exe=$(process_exe "$record_pid")
    role_exe_allowed "$record_role" "$record_exe" || record_exe=$(process_argv0 "$record_pid")
    owned_process "$record_role" "$record_pid" && [ "$record_ticks" = "$(start_ticks "$record_pid")" ] && [ "$record_inode" = "$(process_inode "$record_pid")" ] || return 1
    write_private "$RECORDS/$record_role-$record_pid.identity" "$record_pid|$record_boot|$record_ticks|$record_uid|$record_exe|$record_inode" || return 1
    write_private "$STATE/$record_role.pid" "$record_pid"
}
# 0: the same live process; 1: the recorded process exited; 2: unsafe record/identity.
record_state() {
    identity_file=$1; identity_role=$2
    private_file "$identity_file" || return 2
    ID_FIELDS=$(awk -F '|' '{print NF}' "$identity_file")
    case "$ID_FIELDS" in 5|6) ;; *) return 2;; esac
    ID_PID=$(cut -d '|' -f 1 "$identity_file")
    ID_BOOT=$(cut -d '|' -f 2 "$identity_file")
    ID_TICKS=$(cut -d '|' -f 3 "$identity_file")
    ID_UID=$(cut -d '|' -f 4 "$identity_file")
    ID_EXE=$(cut -d '|' -f 5 "$identity_file")
    ID_INODE=
    if [ "$ID_FIELDS" = 6 ]; then
        ID_INODE=$(cut -d '|' -f 6 "$identity_file")
        case "$ID_INODE" in ''|*[!0-9:]*|:*|*:|*:*:*) return 2;; esac
    fi
    case "$ID_PID:$ID_TICKS:$ID_UID" in *[!0-9:]*|:*|*::*|*:) return 2;; esac
    [ "$ID_PID" -gt 1 ] && [ "${identity_file##*/}" = "$identity_role-$ID_PID.identity" ] || return 2
    case "$ID_BOOT" in ''|*[!a-fA-F0-9-]*) return 2;; esac
    [ "${#ID_BOOT}" = 36 ] || return 2
    [ "$ID_BOOT" = "$(boot_id)" ] || return 1
    process_running "$ID_PID" || return 1
    [ "$ID_TICKS" = "$(start_ticks "$ID_PID")" ] || return 1
    [ "$ID_UID" = "$(process_uid "$ID_PID")" ] && owned_process "$identity_role" "$ID_PID" || return 2
    if [ "$ID_FIELDS" = 6 ]; then [ "$ID_INODE" = "$(process_inode "$ID_PID")" ] || return 2; fi
    if [ "$ID_EXE" != "$(process_exe "$ID_PID")" ]; then
        [ "$ID_FIELDS" = 6 ] && [ "$ID_EXE" = "$(process_argv0 "$ID_PID")" ] && deleted_apk_exe_allowed "$identity_role" "$ID_PID" "$(process_exe "$ID_PID")" || return 2
    fi
    return 0
}
legacy_upgrade_allowed() {
    legacy_file=$1; legacy_role=$2
    private_file "$legacy_file" && [ "$(awk -F '|' '{print NF}' "$legacy_file")" = 5 ] || return 1
    legacy_pid=$(cut -d '|' -f 1 "$legacy_file")
    legacy_ticks=$(cut -d '|' -f 3 "$legacy_file")
    legacy_uid=$(cut -d '|' -f 4 "$legacy_file")
    legacy_exe=$(cut -d '|' -f 5 "$legacy_file")
    case "$legacy_pid:$legacy_ticks:$legacy_uid" in *[!0-9:]*|:*|*::*|*:) return 1;; esac
    [ "$legacy_pid" -gt 1 ] && [ "${legacy_file##*/}" = "$legacy_role-$legacy_pid.identity" ] || return 1
    [ "$(cut -d '|' -f 2 "$legacy_file")" = "$(boot_id)" ] && [ "$legacy_ticks" = "$(start_ticks "$legacy_pid")" ] && [ "$legacy_uid" = "$(process_uid "$legacy_pid")" ] || return 1
    [ "$legacy_exe" = "$(process_argv0 "$legacy_pid")" ] && role_exe_allowed "$legacy_role" "$legacy_exe" && deleted_apk_exe_allowed "$legacy_role" "$legacy_pid" "$(process_exe "$legacy_pid")" && owned_process "$legacy_role" "$legacy_pid"
}
prepare_records() {
    [ ! -L "$RECORDS" ] && { [ ! -e "$RECORDS" ] || [ -d "$RECORDS" ]; } || return 1
    mkdir -p "$RECORDS" && chown 0:0 "$RECORDS" && chmod 700 "$RECORDS"
}
discover_processes() {
    prepare_records || return 1
    # Recover upgraded APK processes and children orphaned by an old supervisor.
    # Require their package executable, UID and exact isolated configuration args.
    for proc_exe in /proc/[0-9]*/exe; do
        proc_pid=${proc_exe#/proc/}; proc_pid=${proc_pid%/exe}
        proc_target=$(process_exe "$proc_pid")
        case "$proc_target" in
            */seraph-supervisor-android-arm64) proc_role=supervisor;;
            */lilypad-android-arm64) proc_role=game;;
            */seraph-admin-android-arm64) proc_role=admin;;
            */postgres) proc_role=postgres;;
            "$RUNTIME/seraph-resource-daemon-android-arm64") proc_role=broker;;
            *) continue;;
        esac
        owned_process "$proc_role" "$proc_pid" || continue
        proc_record="$RECORDS/$proc_role-$proc_pid.identity"
        if [ -e "$proc_record" ] || [ -L "$proc_record" ]; then
            record_state "$proc_record" "$proc_role"; proc_state=$?
            case "$proc_state" in
                0) if [ "$ID_FIELDS" = 6 ]; then continue; fi;;
                1) rm -f "$proc_record" || return 1;;
                *) legacy_upgrade_allowed "$proc_record" "$proc_role" || { log "unsafe $proc_role identity; preserving record"; return 1; };;
            esac
        fi
        record_process "$proc_role" "$proc_pid" || return 1
    done
}
role_pid() {
    count=0; found_pid=
    for identity in "$RECORDS/$1-"*.identity; do
        [ -e "$identity" ] || [ -L "$identity" ] || continue
        record_state "$identity" "$1"; result=$?
        case "$result" in 0) count=$((count+1)); found_pid=$ID_PID;; 1) ;; *) return 2;; esac
    done
    [ "$count" -eq 1 ] || return 1
    printf '%s\n' "$found_pid"
}
socket_owned() {
    socket_pid=$1; socket_inode=$2
    [ -n "$socket_inode" ] || return 1
    for socket_fd in /proc/"$socket_pid"/fd/*; do
        [ "$(readlink "$socket_fd" 2>/dev/null)" = "socket:[$socket_inode]" ] && return 0
    done
    return 1
}
unix_listener_owned() {
    listener_pid=$1; listener_path=$2
    for listener_inode in $(awk -v path="$listener_path" '$8==path && $4=="00010000" {print $7}' /proc/net/unix); do
        socket_owned "$listener_pid" "$listener_inode" && return 0
    done
    return 1
}
tcp_listener_owned() {
    listener_pid=$1; listener_address=$2
    for listener_inode in $(awk -v address="$listener_address" '$2==address && $4=="0A" {print $10}' /proc/net/tcp); do
        socket_owned "$listener_pid" "$listener_inode" && return 0
    done
    return 1
}
http_ready() {
    { printf 'GET %s HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n' "$2"; sleep 1; } | /system/bin/nc -w 2 -W 2 -q 2 127.0.0.1 "$1" 2>/dev/null | {
        IFS= read -r http_line
        cat >/dev/null
        case "$http_line" in 'HTTP/1.1 200 '*|'HTTP/1.0 200 '*) return 0;; *) return 1;; esac
    }
}
services_ready() {
    ready_supervisor=$(role_pid supervisor) && ready_game=$(role_pid game) && ready_admin=$(role_pid admin) && ready_postgres=$(role_pid postgres) && ready_broker=$(role_pid broker) || return 1
    for ready_pid in "$ready_supervisor" "$ready_game" "$ready_admin" "$ready_postgres" "$ready_broker"; do host_cgroup_allowed "$ready_pid" || return 1; done
    [ "$(sed -n 's/.*"pid":\([0-9]*\).*/\1/p' "$STATUS" 2>/dev/null)" = "$ready_supervisor" ] && grep -F '"state":"ready"' "$STATUS" >/dev/null 2>&1 || return 1
    unix_listener_owned "$ready_broker" @seraph.resources.v1 && unix_listener_owned "$ready_postgres" "$SERVER/run/.s.PGSQL.15432" || return 1
    tcp_listener_owned "$ready_game" 0100007F:480B && tcp_listener_owned "$ready_admin" 0100007F:494F || return 1
    http_ready 18443 /readyz && http_ready 18767 /api/health
}
endpoints_present() {
    awk '$4=="0A" && $2 ~ /:(480B|494F|3C48)$/ {found=1} END {exit !found}' /proc/net/tcp /proc/net/tcp6 && return 0
    awk -v pg="$SERVER/run/.s.PGSQL.15432" '$8=="@seraph.resources.v1" || $8==pg {found=1} END {exit !found}' /proc/net/unix
}
endpoints_clear() { [ -r /proc/net/tcp ] && [ -r /proc/net/tcp6 ] && [ -r /proc/net/unix ] && ! endpoints_present; }
records_running() {
    live=0; unsafe=0
    for check_role in supervisor game admin postgres broker; do
        for identity in "$RECORDS/$check_role-"*.identity; do
            [ -e "$identity" ] || [ -L "$identity" ] || continue
            record_state "$identity" "$check_role"; result=$?
            case "$result" in 0) live=1;; 1) ;; *) unsafe=1;; esac
        done
    done
    [ "$unsafe" = 0 ] || return 2
    [ "$live" = 1 ]
}
service_status() {
    discover_processes || return 2
    records_running; result=$?
    case "$result" in
        0) services_ready && return 0; return 2;;
        1) endpoints_clear && return 1; return 2;;
        *) return 2;;
    esac
}
signal_group() {
    signal_roles=$1; signal_name=$2
    signal_failed=0
    for signal_role in $signal_roles; do
        for identity in "$RECORDS/$signal_role-"*.identity; do
            [ -e "$identity" ] || [ -L "$identity" ] || continue
            record_state "$identity" "$signal_role"; result=$?
            case "$result" in
                0) kill -"$signal_name" "$ID_PID" 2>/dev/null || { process_running "$ID_PID" && signal_failed=1; };;
                1) ;;
                *) signal_failed=1; log "unsafe $signal_role stop identity";;
            esac
        done
    done
    [ "$signal_failed" = 0 ]
}
wait_group() {
    wait_roles=$1; wait_limit=$2
    wait_start=$(monotonic_ticks) || return 2
    case "$wait_start" in ''|*[!0-9]*) return 2;; esac
    wait_deadline=$((wait_start+wait_limit))
    [ "$wait_deadline" -ge "$wait_start" ] || return 2
    while :; do
        wait_live=0; wait_unsafe=0
        for wait_role in $wait_roles; do
            for identity in "$RECORDS/$wait_role-"*.identity; do
                [ -e "$identity" ] || [ -L "$identity" ] || continue
                record_state "$identity" "$wait_role"; result=$?
                case "$result" in
                    0) wait_live=1;;
                    1) rm -f "$identity" || wait_unsafe=1;;
                    *) wait_unsafe=1;;
                esac
            done
        done
        [ "$wait_unsafe" = 0 ] || return 2
        [ "$wait_live" = 1 ] || return 0
        wait_now=$(monotonic_ticks) || return 2
        case "$wait_now" in ''|*[!0-9]*) return 2;; esac
        [ "$wait_now" -lt "$wait_deadline" ] || return 1
        sleep 0.1
    done
}
stop_group() {
    stop_roles=$1; stop_signal=$2; stop_grace=$3; stop_force=$4
    signal_group "$stop_roles" "$stop_signal" || return 1
    wait_group "$stop_roles" "$stop_grace"; result=$?
    [ "$result" = 0 ] && return 0
    [ "$result" = 1 ] && [ "$stop_force" -gt 0 ] || return 1
    signal_group "$stop_roles" KILL && wait_group "$stop_roles" "$stop_force"
}
stop_server() {
    # STOP never requires current APK binaries, keys or a prepared app instance.
    discover_processes || return 1
    stop_failed=0
    stop_group 'supervisor admin game' TERM 80 20 || stop_failed=1
    # SIGINT is PostgreSQL's fast shutdown; preserve recovery/WAL on timeout.
    # Keep the database and broker alive if HTTP processes could not be stopped.
    if [ "$stop_failed" = 0 ]; then
        stop_group postgres INT 150 0 || stop_failed=1
        stop_group broker TERM 30 20 || stop_failed=1
    fi
    discover_processes || stop_failed=1
    records_running; result=$?
    [ "$result" = 1 ] || stop_failed=1
    endpoints_clear || stop_failed=1
    [ "$stop_failed" = 0 ] || { log "service stop incomplete; identities preserved"; return 1; }
    for stopped_role in supervisor admin game postgres broker; do rm -f "$STATE/$stopped_role.pid" || return 1; done
    return 0
}
verify_stopped() {
    # Read-only proof for an older boot host: no record or control-file writes.
    [ ! -e "$STATE/request" ] && [ ! -L "$STATE/request" ] || return 1
    if [ -e "$RECORDS" ] || [ -L "$RECORDS" ]; then
        [ -d "$RECORDS" ] && [ ! -L "$RECORDS" ] && [ "$(stat -c '%u:%g:%a' "$RECORDS")" = '0:0:700' ] || return 1
        records_running; verify_result=$?
        [ "$verify_result" = 1 ] || return 1
    fi
    for verify_proc in /proc/[0-9]*/exe; do
        verify_pid=${verify_proc#/proc/}; verify_pid=${verify_pid%/exe}
        verify_exe=$(process_exe "$verify_pid")
        case "$verify_exe" in
            */seraph-supervisor-android-arm64) verify_role=supervisor;;
            */lilypad-android-arm64) verify_role=game;;
            */seraph-admin-android-arm64) verify_role=admin;;
            */postgres) verify_role=postgres;;
            "$RUNTIME/seraph-resource-daemon-android-arm64") verify_role=broker;;
            *) continue;;
        esac
        owned_process "$verify_role" "$verify_pid" && return 1
    done
    endpoints_clear
}
copy_runtime() {
    mkdir -p "$RUNTIME" && chown 0:0 "$RUNTIME" && chmod 755 "$RUNTIME" || return 1
    source="$SERVER/resource/seraph-resource-daemon-android-arm64"
    destination="$RUNTIME/seraph-resource-daemon-android-arm64"
    [ -f "$source" ] && [ ! -L "$source" ] && [ ! -L "$destination" ] && [ ! -L "$destination.tmp" ] || return 1
    # Atomic rename avoids overwriting the executable inode of a running broker.
    cp "$source" "$destination.tmp" && chown 0:0 "$destination.tmp" && chmod 755 "$destination.tmp" && mv -f "$destination.tmp" "$destination"
}
prepare_environment() {
    APP_UID=$(stat -c '%u' "$FILES") || return 1
    APP_GID=$(stat -c '%g' "$FILES") || return 1
    case "$APP_UID:$APP_GID" in *[!0-9:]*|0:*|*:0|:*|*:) return 1;; esac
    native_bin_file="$STATE/native-bin-dir"
    private_file "$native_bin_file" || { log "invalid native executable directory record"; return 1; }
    EXEC=$(cat "$native_bin_file") || return 1
    case "$EXEC" in /data/app/*/org.seraph.manager-*/lib/arm64) ;; *) log "invalid APK native executable directory"; return 1;; esac
    [ -d "$EXEC" ] && [ ! -L "$EXEC" ] || return 1
    for item in initdb pg_ctl postgres createdb psql pg_isready lilypad-android-arm64 seraph-admin-android-arm64 seraph-supervisor-android-arm64; do
        executable="$EXEC/$item"
        [ -f "$executable" ] && [ ! -L "$executable" ] && [ -x "$executable" ] || return 1
    done
    export LD_LIBRARY_PATH="$SERVER/lib"
    export PATH="$EXEC:$SERVER/bin:/system/bin:/system/xbin"
    export PGPASSWORD="$(cat "$SERVER/instance/private/db-password")"
    export PGSHAREDIR="$SERVER/share/postgresql"
    export SERAPH_SHMEM_DIR="$FILES/s"
    export TZ=UTC0 PGTZ=UTC0
    mkdir -p "$LOGDIR" "$DATA" || return 1
    chown "$APP_UID:$APP_GID" "$LOGDIR" || return 1
    for logfile in postgresql.log supervisor.log pg-stop.log; do
        touch "$LOGDIR/$logfile" && chown "$APP_UID:$APP_GID" "$LOGDIR/$logfile" && chmod 600 "$LOGDIR/$logfile" || return 1
    done
}
start_broker() {
    broker="$RUNTIME/seraph-resource-daemon-android-arm64"
    broker_config="$STATE/resource-broker.json"
    source_config="$SERVER/instance/private/resource-broker.json"
    [ -f "$source_config" ] && [ ! -L "$source_config" ] && [ ! -L "$broker_config" ] && [ ! -L "$broker_config.tmp" ] || return 1
    cp "$source_config" "$broker_config.tmp" && chown 0:0 "$broker_config.tmp" && chmod 600 "$broker_config.tmp" && mv -f "$broker_config.tmp" "$broker_config" || return 1
    "$broker" -check -config "$broker_config" >> "$STATE/broker.log" 2>&1 || return 1
    nohup "$broker" -config "$broker_config" >> "$STATE/broker.log" 2>&1 </dev/null &
    broker_pid=$!
    tries=0
    while [ "$tries" -lt 50 ]; do
        if owned_process broker "$broker_pid"; then
            record_process broker "$broker_pid" || return 1
            unix_listener_owned "$broker_pid" @seraph.resources.v1 && return 0
        fi
        tries=$((tries+1)); sleep 0.1
    done
    log "resource broker readiness timeout"
    return 1
}
start_postgres() {
    if [ ! -f "$DATA/PG_VERSION" ]; then
        chown "$APP_UID:$APP_GID" "$DATA" || return 1
        "$DROPUID" "$APP_UID" "$APP_GID" "$EXEC/initdb" -L "$FILES/pg" -D "$DATA" -U seraph_android --pwfile="$SERVER/instance/private/db-password" --auth-host=scram-sha-256 --auth-local=scram-sha-256 --encoding=UTF8 --locale=C >> "$LOGDIR/database-init.log" 2>&1 || return 1
    fi
    [ "$(stat -c '%u:%g' "$DATA")" = "$APP_UID:$APP_GID" ] || { log "database owner mismatch; preserving database"; return 1; }
    pg_config="$DATA/postgresql.conf"
    if ! grep -F '# Seraph native manager' "$pg_config" >/dev/null 2>&1; then
        printf "\n# Seraph native manager\nlisten_addresses = '127.0.0.1'\nport = 15432\nunix_socket_directories = '%s'\nmax_connections = 12\nshared_buffers = '32MB'\nwork_mem = '2MB'\n" "$SERVER/run" >> "$pg_config"
        chown "$APP_UID:$APP_GID" "$pg_config" || return 1
    fi
    "$DROPUID" "$APP_UID" "$APP_GID" "$EXEC/postgres" -D "$DATA" >> "$LOGDIR/postgresql.log" 2>&1 </dev/null &
    pg_pid=$!
    tries=0
    while [ "$tries" -lt 60 ]; do
        if owned_process postgres "$pg_pid"; then
            record_process postgres "$pg_pid" || return 1
            "$EXEC/pg_isready" -h "$SERVER/run" -p 15432 -U seraph_android -d postgres >/dev/null 2>&1 && break
        fi
        tries=$((tries+1)); sleep 1
    done
    [ "$tries" -lt 60 ] || { log "PostgreSQL readiness timeout"; return 1; }
    query=$("$EXEC/psql" -h "$SERVER/run" -p 15432 -U seraph_android -d postgres -At -c "SELECT 1 FROM pg_database WHERE datname = 'seraph_android_test'") || return 1
    if [ "$query" != 1 ]; then "$EXEC/createdb" -h "$SERVER/run" -p 15432 -U seraph_android seraph_android_test >> "$LOGDIR/createdb.log" 2>&1 || return 1; fi
}
start_server() {
    discover_processes || return 1
    if services_ready; then return 0; fi
    # Repair a partial previous start only after proving its processes stopped.
    stop_server || return 1
    [ -f "$SERVER/instance/private/db-password" ] && [ -x "$DROPUID" ] || { log "manager data is not prepared"; return 1; }
    prepare_environment && copy_runtime && start_broker && start_postgres || return 1
    rm -f "$STATUS" || return 1
    "$EXEC/seraph-supervisor-android-arm64" -game "$EXEC/lilypad-android-arm64" -admin "$EXEC/seraph-admin-android-arm64" -config "$CONFIG" -enable-android-sdk -sdk-config "$SERVER/instance/private/sdk-gateway.json" -postgres "unix:$SERVER/run/.s.PGSQL.15432" -status "$STATUS" >> "$LOGDIR/supervisor.log" 2>&1 </dev/null &
    supervisor_pid=$!
    tries=0
    while [ "$tries" -lt 120 ]; do
        discover_processes || return 1
        services_ready && return 0
        if grep -F '"state":"failed"' "$STATUS" >/dev/null 2>&1; then log "supervisor reported failure"; return 1; fi
        tries=$((tries+1)); sleep 0.5
    done
    log "supervisor readiness timeout"
    return 1
}
check_host() {
    private_file "$STATE/host.pid" && private_file "$STATE/host.identity" || return 1
    check_pid=$(cat "$STATE/host.pid")
    case "$check_pid" in ''|*[!0-9]*) return 1;; esac
    process_running "$check_pid" && [ "$(process_uid "$check_pid")" = 0 ] && host_cgroup_allowed "$check_pid" || return 1
    arg_present "$check_pid" "$MODDIR/host.sh" && arg_present "$check_pid" "$MODDIR" && arg_present "$check_pid" "$STATE" || return 1
    [ "$(cut -d '|' -f 1 "$STATE/host.identity")" = "$check_pid" ] || return 1
    [ "$(cut -d '|' -f 2 "$STATE/host.identity")" = "$(sha256sum "$MODDIR/host.sh" | cut -d ' ' -f 1)" ] || return 1
    private_file "$STATE/host.process" || return 1
    [ "$(cat "$STATE/host.process")" = "$check_pid|$(boot_id)|$(start_ticks "$check_pid")|0|$(process_exe "$check_pid")" ]
}
# Keep bootstrap validation available without entering the daemon control loop.
case "${3:-}" in
    --check-host) check_host; exit $?;;
    --verify-stopped)
        [ "$(id -u)" = 0 ] && [ ! -L "$STATE" ] || exit 1
        if verify_stopped; then printf '0|stopped|services stopped\n'; exit 0; fi
        printf '0|failed|service stop cannot be verified\n'; exit 1;;
    --stop-once)
        [ "$(id -u)" = 0 ] && [ ! -L "$STATE" ] || exit 1
        mkdir -p "$STATE" && chown 0:0 "$STATE" && chmod 700 "$STATE" || exit 1
        [ ! -e "$STATE/request" ] && [ ! -L "$STATE/request" ] || { printf '0|failed|pending host command prevents one-shot stop\n'; exit 1; }
        if stop_server && verify_stopped; then printf '0|stopped|services stopped\n'; exit 0; fi
        printf '0|failed|native service stop incomplete\n'; exit 1;;
esac

# DAEMON ENTRY (tests source only the functions above this marker).
[ "$(id -u)" = 0 ] && [ ! -L "$STATE" ] && [ ! -L "$MODDIR" ] || exit 1
mkdir -p "$STATE" && chown 0:0 "$STATE" && chmod 700 "$STATE" || exit 1
prepare_records || exit 1
write_private "$STATE/host.cgroup" "$(process_cgroup $$)" || exit 1
if ! host_cgroup_allowed $$; then log "host cgroup is inside app freezer"; exit 1; fi
host_hash=$(sha256sum "$MODDIR/host.sh" | cut -d ' ' -f 1)
[ "${#host_hash}" -eq 64 ] || exit 1
write_private "$STATE/host.process" "$$|$(boot_id)|$(start_ticks $$)|0|$(process_exe $$)" && write_private "$STATE/host.pid" "$$" && write_private "$STATE/host.identity" "$$|$host_hash" || exit 1
log "host ready outside app freezer"
trap 'log "host termination requested"; stop_server || log "host shutdown incomplete"; exit 1' TERM INT
while :; do
    if [ -f "$STATE/request" ]; then
        if ! private_file "$STATE/request"; then log "unsafe request file"; exit 1; fi
        request=$(cat "$STATE/request" 2>/dev/null)
        rm -f "$STATE/request" || exit 1
        REQUEST_ID=$(printf '%s\n' "$request" | cut -d '|' -f 1)
        action=$(printf '%s\n' "$request" | cut -d '|' -f 2)
        case "$REQUEST_ID" in ''|*[!0-9]*) REQUEST_ID=0;; esac
        case "$action" in
            start) if start_server; then write_response ready "services ready"; else log "native host start failed"; stop_server >/dev/null 2>&1 || log "start cleanup incomplete"; write_response failed "native host start failed; see host.log"; fi;;
            stop) if stop_server; then write_response stopped "services stopped"; else write_response failed "native host stop incomplete; see host.log"; fi;;
            status) service_status; result=$?; case "$result" in 0) write_response ready "services ready";; 1) write_response stopped "services stopped";; *) write_response failed "service health or identity check failed";; esac;;
            *) write_response failed "unknown host command";;
        esac
    fi
    sleep 1
done
