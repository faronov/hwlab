#!/bin/sh
# Back up the JN5169 Zigbee chip of an OpenLumi gateway (read only).
#
# Run as root on the gateway, from the directory holding this script,
# jn516x-tool-readonly-linux-armv7 and SHA256SUMS:
#
#   sh ./openlumi-backup.sh [NEW-DIRECTORY]
#
# It stops the services that hold the chip's port, notes which ones, and
# starts exactly those again on every exit (success, error, Ctrl-C, a
# dropped SSH session). It runs the tool's info, backup and check and
# writes a report (NEW-DIRECTORY.report.txt) to send back. The backup holds
# the network key: never share the backup directory itself.
#
# Exit status: the tool's (0 ok, 1 error, 3 read protected, 5 the chip may
# still be in its bootloader), 10 refused before anything was stopped.

set -u
umask 077

PORT=${JN_PORT:-/dev/ttymxc1}
PROC=${JN_PROC:-/proc}
INITD=${JN_INITD:-/etc/init.d}
# Services known to use the port now and then (also stopped when they run
# without holding it at this moment).
KNOWN=${JN_KNOWN:-"zigbee2mqtt zesp32"}

KIT=$(cd "$(dirname "$0")" && pwd)
TOOL=$KIT/jn516x-tool-readonly-linux-armv7
OUT=${1:-/tmp/jn-backup-$(date +%Y%m%d-%H%M%S)}
case $OUT in /*) ;; *) OUT=$(pwd)/$OUT ;; esac
REPORT=$OUT.report.txt

STOPPED=""
TOOLPID=""
SIGNALED=""
DONE=""

say() { echo "$*"; echo "$*" >>"$REPORT"; }

refuse() {
	echo "openlumi-backup: $*" >&2
	exit 10
}

# PIDs (other than ours) with the port open.
holders() {
	for fd in "$PROC"/[0-9]*/fd/*; do
		[ -e "$fd" ] || [ -L "$fd" ] || continue
		[ "$(readlink "$fd" 2>/dev/null)" = "$PORT" ] || continue
		p=${fd#"$PROC"/}
		p=${p%%/*}
		[ "$p" = "$$" ] || echo "$p"
	done | sort -u
}

ppid_of() {
	sed 's/.*) //' "$PROC/$1/stat" 2>/dev/null | cut -d' ' -f2
}

comm_of() {
	cat "$PROC/$1/comm" 2>/dev/null || echo "?"
}

# PIDs of a procd service's instances (none when not a running procd service).
service_pids() {
	command -v ubus >/dev/null 2>&1 || return 0
	ubus call service list "{\"name\":\"$1\"}" 2>/dev/null |
		jsonfilter -e '@[*].instances[*].pid' 2>/dev/null
}

# The procd service a PID belongs to (itself or an ancestor is an instance).
service_of() {
	p=$1
	while [ -n "$p" ] && [ "$p" -gt 1 ] 2>/dev/null; do
		for s in $SERVICES; do
			for i in $(service_pids "$s"); do
				[ "$i" = "$p" ] && { echo "$s"; return 0; }
			done
		done
		p=$(ppid_of "$p")
	done
	return 1
}

restart_services() {
	[ -n "$DONE" ] && return
	DONE=1
	for s in $STOPPED; do
		if "$INITD/$s" start >>"$REPORT" 2>&1; then
			say "started again: $s"
		else
			say "FAILED to start again: $s (run: $INITD/$s start)"
		fi
	done
	[ -n "$STOPPED" ] || say "no service was stopped"
}

on_signal() {
	SIGNALED=1
	# A background job ignores SIGINT here: ask the tool to stop with TERM;
	# it returns the chip to its firmware first.
	[ -n "$TOOLPID" ] && kill -TERM "$TOOLPID" 2>/dev/null
}

# Runs the tool with its output in the report and on the screen; sets RC.
run_tool() {
	say ""
	say "\$ jn516x-tool $*"
	log=$OUT.tool.txt
	: >"$log"
	"$TOOL" "$@" >"$log" 2>&1 &
	TOOLPID=$!
	tail -f "$log" 2>/dev/null &
	tailpid=$!
	while :; do
		wait "$TOOLPID"
		RC=$?
		kill -0 "$TOOLPID" 2>/dev/null || break
	done
	TOOLPID=""
	sleep 1
	kill "$tailpid" 2>/dev/null
	wait "$tailpid" 2>/dev/null
	cat "$log" >>"$REPORT"
	rm -f "$log"
	say "exit status $RC"
}

finish() {
	rc=$1
	restart_services
	say ""
	case $rc in
	0) say "RESULT: backup complete and checked: $OUT" ;;
	3) say "RESULT: the chip is read protected: no backup is possible on this gateway" ;;
	5) say "RESULT: the chip may still be in its bootloader: run this script again (with a new directory), or power the gateway off and on" ;;
	*) say "RESULT: no backup (exit status $rc); see above" ;;
	esac
	[ -n "$SIGNALED" ] && say "(interrupted)"
	echo
	echo "Report to send back: $REPORT (it holds no keys)."
	[ "$rc" = 0 ] && echo "Copy $OUT off the gateway now (/tmp is gone at the next reboot); never share it."
}

# Refusals before anything is touched.
# JN_UID: tests only (the tool itself refuses hardware access without root).
[ "${JN_UID:-$(id -u)}" = 0 ] || refuse "run as root"
[ -x "$TOOL" ] || chmod +x "$TOOL" 2>/dev/null
[ -f "$KIT/SHA256SUMS" ] || refuse "$KIT/SHA256SUMS is missing: copy the whole kit directory"
if ! (cd "$KIT" && grep ' jn516x-tool-readonly-linux-armv7$' SHA256SUMS | sha256sum -c -) >/dev/null 2>&1; then
	refuse "the tool does not match SHA256SUMS: copy it again (do not run it)"
fi
[ ! -e "$OUT" ] || refuse "$OUT exists: name a new directory"
[ ! -e "$REPORT" ] || refuse "$REPORT exists: name a new directory"
[ -e "$PORT" ] || refuse "$PORT does not exist: is this an OpenLumi gateway?"

SERVICES=""
for f in "$INITD"/*; do
	[ -x "$f" ] || continue
	SERVICES="$SERVICES ${f##*/}"
done

# Which services to stop: those holding the port, and the known ones running.
TOSTOP=""
for p in $(holders); do
	if s=$(service_of "$p"); then
		case " $TOSTOP " in *" $s "*) ;; *) TOSTOP="$TOSTOP $s" ;; esac
	else
		refuse "process $p ($(comm_of "$p")) holds $PORT and is no service this script can stop and start again: stop it yourself, run this again, start it afterwards"
	fi
done
for s in $KNOWN; do
	[ -x "$INITD/$s" ] && [ -n "$(service_pids "$s")" ] || continue
	case " $TOSTOP " in *" $s "*) ;; *) TOSTOP="$TOSTOP $s" ;; esac
done

{
	echo "openlumi-backup report"
	echo "date (UTC): $(date -u +%Y-%m-%dT%H:%M:%SZ)"
	echo "board: $(cat /tmp/sysinfo/board_name 2>/dev/null) / $(cat /tmp/sysinfo/model 2>/dev/null)"
	grep -E '^DISTRIB_(ID|RELEASE|REVISION|TARGET)=' /etc/openwrt_release 2>/dev/null
	echo "jntools: $(opkg list-installed jntools 2>/dev/null || apk list -I jntools 2>/dev/null)"
	ls -l /usr/share/iot/ 2>&1
	sha256sum /usr/share/iot/FlashProgrammerExtension_JN5169.bin 2>&1
	sha256sum "$TOOL" | sed 's|  .*/|  |'
	echo "services to stop:${TOSTOP:- none}"
} >"$REPORT"

trap 'restart_services' EXIT
trap 'on_signal' INT TERM HUP

for s in $TOSTOP; do
	if "$INITD/$s" stop >>"$REPORT" 2>&1; then
		STOPPED="$STOPPED $s"
		say "stopped: $s"
	else
		STOPPED="$STOPPED $s"
		say "could not stop: $s"
	fi
done

# Wait up to 15 s for the port to be free.
n=0
while [ -n "$(holders)" ] && [ $n -lt 15 ] && [ -z "$SIGNALED" ]; do
	sleep 1
	n=$((n + 1))
done
left=$(holders)
if [ -n "$left" ]; then
	for p in $left; do say "still holds $PORT: $p ($(comm_of "$p"))"; done
	finish 1
	exit 1
fi

say "The Zigbee network is off the air from now until the services are started again (estimated: about a minute; up to about 6 minutes if the link falls back to 38400 Bd; not yet timed on a gateway)."
run_tool info
if [ "$RC" != 0 ] || [ -n "$SIGNALED" ]; then
	[ "$RC" = 0 ] && RC=1
	finish "$RC"
	exit "$RC"
fi
run_tool backup "$OUT"
if [ "$RC" != 0 ] || [ -n "$SIGNALED" ]; then
	[ "$RC" = 0 ] && RC=1
	finish "$RC"
	exit "$RC"
fi
run_tool check "$OUT"
if [ "$RC" = 0 ] && [ -z "$SIGNALED" ]; then
	say ""
	say "SHA256SUMS of the backup (compare with the copy on your computer):"
	cat "$OUT/SHA256SUMS" >>"$REPORT"
	cat "$OUT/SHA256SUMS"
fi
[ "$RC" = 0 ] && [ -n "$SIGNALED" ] && RC=1
finish "$RC"
exit "$RC"
