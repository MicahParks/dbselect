#!/usr/bin/env bash
# One scenario of dev/desktop-test/prove.sh, run in dbselect-desktop-test: a virtual display, a session bus, and a
# secret store of its own, the app's dev build on them as a desktop starts it (no terminal, empty standard input),
# its RPCs called with curl, and each prompt answered with xdotool. /work holds the binaries (bin/) and takes the
# screenshots (shots/) and logs (logs/). DB_ROLE and DB_PASSWORD are a role of the compose PostgreSQL, reached on
# the compose network as postgres:5432, whose password only the store under test is given.
set -uo pipefail
export LANG=C.UTF-8 HOME=/tmp/home XDG_RUNTIME_DIR=/tmp/run DISPLAY=:99
export DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/run/bus
scenario=$1
work=/work
logs=$work/logs/$scenario
mkdir -p "$HOME" "$logs" "$work/shots"
app=127.0.0.1:18111
timeout_s=5
failed=0

say() { printf '%s\n' "$*"; }
check() {
    local what=$1
    shift
    if "$@"; then say "ok   $what"; else say "FAIL $what"; failed=1; fi
}
shot() {
    import -window root "$work/shots/$scenario-$1.png"
    say "shot $work/shots/$scenario-$1.png"
}
random() { head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

start_session() {
    mkdir -p "$XDG_RUNTIME_DIR" && chmod 700 "$XDG_RUNTIME_DIR"
    Xvfb :99 -screen 0 1280x800x24 -nolisten tcp >"$logs/xvfb.log" 2>&1 &
    dbus-daemon --session --address="$DBUS_SESSION_BUS_ADDRESS" --fork --nopidfile
    until xdpyinfo >/dev/null 2>&1; do sleep 0.1; done
}

# The display has no window manager: a window is found by its title among the viewable top-level ones (xdotool's
# search by name missed Qt's), and keys reach the window under the pointer once a click on its margin has made it
# the active one.
windows() {
    local w
    for w in $(xwininfo -root -children 2>/dev/null | awk '/^ +0x/ { print $1 }'); do
        xwininfo -id "$w" 2>/dev/null | grep -q IsViewable && printf '%d %s\n' "$w" "$(xdotool getwindowname "$w" 2>/dev/null)"
    done
}
titled() { windows | grep -E -- "$1" | cut -d' ' -f1; }
window() {
    local w i
    for ((i = 0; i < ${2:-100}; i++)); do
        w=$(titled "$1" | head -1)
        [ -n "$w" ] && { echo "$w"; return 0; }
        sleep 0.2
    done
    return 1
}
up() { windows | grep -q "^$1 "; }
closed() { ! up "$1"; }
eventually() {
    local i
    for ((i = 0; i < 50; i++)); do
        "$@" && return 0
        sleep 0.2
    done
    return 1
}
point() {
    local X Y WIDTH HEIGHT SCREEN WINDOW
    eval "$(xdotool getwindowgeometry --shell "$1")"
    xdotool mousemove $((X + WIDTH / 2)) $((Y + 6)) click 1
    sleep 0.5
}
answer() {
    point "$1"
    xdotool type --delay 10 -- "$2"
    xdotool key Return
}
dismiss() {
    point "$1"
    xdotool key Escape
}

# owner is the program that holds a name on the session bus.
owner() {
    local pid
    pid=$(dbus-send --session --print-reply --dest=org.freedesktop.DBus / org.freedesktop.DBus.GetConnectionUnixProcessID "string:$1" 2>/dev/null | awk '/uint32/ { print $2 }')
    [ -n "$pid" ] && cat "/proc/$pid/comm"
}
owned_by() {
    local i
    for ((i = 0; i < 50; i++)); do
        [ "$(owner "$1")" = "$2" ] && return 0
        sleep 0.2
    done
    return 1
}

start_app() {
    printf '{"connectTimeout": "%ss"}\n' "$timeout_s" >"$HOME/dbselect.json"
    setsid "$work/bin/dbselect-dev" -config "$HOME/dbselect.json" -ui "$app" </dev/null >"$logs/app.log" 2>&1 &
    until curl -s -o /dev/null "http://$app/"; do sleep 0.1; done
}

# call sets code, secs, and body: an RPC's HTTP status, how long it took, and what it answered.
call() {
    local start=$EPOCHREALTIME response
    response=$(curl -sS -H 'Content-Type: application/json' --data-binary @- -w '\n%{http_code}' "http://$app/dbselect.v1.$1" <<<"$2")
    code=${response##*$'\n'}
    body=${response%$'\n'*}
    secs=$(awk -v a="$start" -v b="$EPOCHREALTIME" 'BEGIN { printf "%.1f", b - a }')
}
connect() {
    call DbSelectService/Connect "{\"savedName\":\"$1\"}"
    report
}
# report says what a connect answered: the login it opened, or why not.
report() {
    local what
    what=$(grep -o '"username":"[^"]*"\|"message":".*"' <<<"$body" | head -1)
    say "     connect: HTTP $code in ${secs}s: $what"
}
# connect_bg connects in the background, leaving code, secs, and body in $logs/$2 for collect.
connect_bg() {
    (
        call DbSelectService/Connect "{\"savedName\":\"$1\"}"
        printf '%s\n%s\n%s\n' "$code" "$secs" "$body" >"$logs/$2.tmp"
        mv "$logs/$2.tmp" "$logs/$2"
    ) &
}
collect() {
    until [ -f "$logs/$1" ]; do sleep 0.1; done
    { read -r code; read -r secs; read -r body; } <"$logs/$1"
    report
}
opened() { [ "$code" = 200 ] && grep -q '"connection"' <<<"$body"; }
says() { grep -qF -- "$1" <<<"$body"; }
within() { awk -v s="$secs" -v lo="$1" -v hi="$2" 'BEGIN { exit !(s >= lo && s <= hi) }'; }
server() { printf '"engine":"ENGINE_POSTGRESQL","server":{"host":"postgres","port":5432,"database":"dbselect","username":"%s"%s,"tlsMode":"disable"}' "$DB_ROLE" "$1"; }

# The Secret Service's collection: lock it as the system does when the session locks, and read whether it is.
lock() { dbus-send --session --print-reply --dest=org.freedesktop.secrets /org/freedesktop/secrets org.freedesktop.Secret.Service.Lock "array:objpath:$1" >/dev/null; }
locked() { dbus-send --session --print-reply --dest=org.freedesktop.secrets "$1" org.freedesktop.DBus.Properties.Get string:org.freedesktop.Secret.Collection string:Locked 2>/dev/null | grep -q 'boolean true'; }
unlocked() { ! locked "$1"; }

# keyring runs the keyring's steps on the open Secret Service, the app started: the round trip, a connection saved to
# it and opened, then, locked, the connect that raises the prompt and outlasts connectTimeout, one behind it that
# raises no other, the prompt answered, and the connect after it; then the prompt dismissed, which takes asks
# dismissals, and the connect after that, which asks again.
keyring() {
    local collection=$1 password=$2 asks=$3 prompt dismissals
    check "TestSystemKeyring round-trips through $(owner org.freedesktop.secrets)" \
        env DBSELECT_TEST_KEYRING=1 "$work/bin/secret.test" -test.run '^TestSystemKeyring$' -test.v
    call ConfigService/GetSettings '{}'
    check "the app offers the keyring" says '"keyringAvailable":true'
    call ConfigService/CreateSavedConnection "{\"connection\":{\"name\":\"prod\",\"fields\":{$(server ",\"password\":\"$DB_PASSWORD\"")},\"passwordStore\":\"PASSWORD_STORE_KEYRING\"}}"
    check "a connection saved to the keyring (HTTP $code)" test "$code" = 200
    check "the config file holds no password" bash -c "! grep -qF -- '$DB_PASSWORD' $HOME/dbselect.json && grep -q '\"passwordStore\": \"keyring\"' $HOME/dbselect.json"
    connect prod
    check "it opens while the keyring is unlocked" opened

    lock "$collection"
    check "the keyring is locked" locked "$collection"
    connect_bg prod first
    prompt=$(window .)
    check "the system's prompt rose: $(windows | grep "^$prompt " | cut -d' ' -f2-)" test -n "$prompt"
    shot 1-prompt
    collect first
    check "the connect failed when connectTimeout (${timeout_s}s) ended" within "$timeout_s" $((timeout_s + 1))
    check "it says the keyring did not answer" says "the keyring did not answer in time"
    check "as failed_precondition" says '"code":"failed_precondition"'
    connect prod
    check "a second connect, the prompt still up, fails the same way" says "the keyring did not answer in time"
    check "and raises no second prompt" test "$(windows | wc -l)" = 1
    shot 2-still-one-prompt
    prompt=$(window .)
    answer "$prompt" "$password"
    check "the prompt answered, the keyring is unlocked" eventually unlocked "$collection"
    check "and the prompt closed" eventually closed "$prompt"
    shot 3-answered
    connect prod
    check "the next connect opens" opened
    check "at once" within 0 1

    lock "$collection"
    connect_bg prod dismissed
    prompt=$(window .)
    shot 4-to-dismiss
    dismissals=0
    while [ -n "$prompt" ]; do
        dismiss "$prompt"
        eventually closed "$prompt"
        dismissals=$((dismissals + 1))
        prompt=$(window . 10)
    done
    collect dismissed
    check "the prompt dismissed ($dismissals prompts), the connect fails" test "$dismissals" = "$asks"
    check "and says the keyring stayed locked" says "the keyring stayed locked"
    connect_bg prod again
    check "the next connect raises the prompt again" window . >/dev/null
    collect again
    answer "$(window .)" "$password"
    check "the prompt answered, the keyring is unlocked" eventually unlocked "$collection"
}

# outlasts moves a password from the config file to the keyring, ends the keyring's program at once as a logout does, and
# connects once restart has brought it back. asks is a keyring that then raises its prompt.
outlasts() {
    local program=$1 restart=$2 password=$3 asks=$4 prompt
    call ConfigService/CreateSavedConnection "{\"connection\":{\"name\":\"moved\",\"fields\":{$(server ",\"password\":\"$DB_PASSWORD\"")}}}"
    check "a connection saved to the config file (HTTP $code)" grep -qF -- "$DB_PASSWORD" "$HOME/dbselect.json"
    call ConfigService/MovePasswordsToKeyring '{}'
    pkill -TERM -x "$program"
    check "its password moved to the keyring in ${secs}s" test "$code" = 200
    check "the config file holds no password" bash -c "! grep -qF -- '$DB_PASSWORD' $HOME/dbselect.json"
    until ! pgrep -x "$program" >/dev/null; do sleep 0.1; done
    "$restart" "$password"
    connect_bg moved moved
    if [ -n "$asks" ]; then
        prompt=$(window .)
        answer "$prompt" "$password"
    fi
    collect moved
    [ -z "$asks" ] || connect moved
    check "the keyring's program ended after the move and started again, the connection opens" opened
}

start_gnome() {
    printf '%s' "$1" | gnome-keyring-daemon --daemonize --unlock --components=secrets >"$logs/gnome-keyring.env" 2>>"$logs/gnome-keyring.log"
    check "GNOME Keyring holds the Secret Service" owned_by org.freedesktop.secrets gnome-keyring-d
}
start_kwallet() {
    setsid ksecretd </dev/null >>"$logs/ksecretd.log" 2>&1 &
    check "KWallet holds the Secret Service" owned_by org.freedesktop.secrets ksecretd
}

gnome() {
    local password
    password=$(random)
    start_session
    start_gnome "$password"
    start_app
    keyring /org/freedesktop/secrets/collection/login "$password" 1
    outlasts gnome-keyring-d start_gnome "$password" ""
}

kwallet() {
    local password wizard prompt i
    password=$(random)
    start_session
    mkdir -p "$HOME/.config"
    printf '[Wallet]\nFirst Use=false\nEnabled=true\nDefault Wallet=kdewallet\nClose When Idle=false\nUse One Wallet=true\n' >"$HOME/.config/kwalletrc"
    start_kwallet
    start_app
    call ConfigService/GetSettings '{}'
    say "     before a wallet is made: $(grep -o '"keyringError":"[^"]*"' <<<"$body")"
    check "with no wallet yet, the app offers no keyring" bash -c "! grep -q '\"keyringAvailable\":true' <<<'$body'"

    # A Plasma session's wallet, kdewallet, made as its wizard makes it on first use: classic, with a password.
    dbus-send --session --print-reply --dest=org.kde.ksecretd /ksecretd org.kde.KWallet.openAsync string:kdewallet int64:0 string:dbselect-test boolean:false >/dev/null
    wizard=$(window 'KDE Wallet Service')
    shot 0-new-wallet
    xdotool mousemove --window "$wizard" 120 142 click 1
    sleep 0.3
    xdotool mousemove --window "$wizard" 362 337 click 1
    for ((i = 0; i < 50; i++)); do
        prompt=$(titled 'KDE Wallet Service' | grep -v "^$wizard$" | head -1)
        [ -n "$prompt" ] && break
        sleep 0.2
    done
    point "$prompt"
    xdotool type --delay 10 -- "$password"
    xdotool key Tab
    xdotool type --delay 10 -- "$password"
    xdotool key Return
    check "the wallet kdewallet is made and open" eventually unlocked /org/freedesktop/secrets/collection/kdewallet
    keyring /org/freedesktop/secrets/collection/kdewallet "$password" 2
    outlasts ksecretd start_kwallet "$password" asks
}

# pinentry has gpg-agent ask through program, with its cache emptied, as gpgconf --reload does.
pinentry() {
    printf 'pinentry-program %s\nlog-file %s\nverbose\n' "$1" "$logs/gpg-agent.log" >"$GNUPGHOME/gpg-agent.conf"
    gpgconf --reload gpg-agent
}
running() { pgrep -x "$1" >/dev/null; }
stopped() { ! running "$1"; }

pass_command() {
    local passphrase fingerprint prompt
    passphrase=$(random)
    start_session
    export GNUPGHOME=$HOME/.gnupg
    mkdir -m 700 "$GNUPGHOME"
    gpg --batch --pinentry-mode loopback --passphrase "$passphrase" --quick-gen-key 'dbSelect desktop test <desktop-test@dbselect.invalid>' default default never 2>"$logs/gpg.log"
    fingerprint=$(gpg --list-secret-keys --with-colons | awk -F: '/^fpr/ { print $10; exit }')
    check "pass init with the key" pass init "$fingerprint"
    printf '%s\nusername: %s\n' "$DB_PASSWORD" "$DB_ROLE" | pass insert -m databases/prod >/dev/null
    check "pass insert -m databases/prod, the password on the first line and another under it" test -f "$HOME/.password-store/databases/prod.gpg"
    pinentry /usr/bin/pinentry-gnome3
    start_app
    call ConfigService/CreateSavedConnection "{\"connection\":{\"name\":\"prod\",\"fields\":{$(server '')},\"passwordStore\":\"PASSWORD_STORE_COMMAND\",\"passwordCommand\":[\"pass\",\"show\",\"databases/prod\"]}}"
    check "a connection saved with pass show databases/prod (HTTP $code)" test "$code" = 200
    check "the config file holds the command and no password" bash -c "! grep -qF -- '$DB_PASSWORD' $HOME/dbselect.json && grep -q '\"passwordCommand\"' $HOME/dbselect.json"
    call ConfigService/CreateSavedConnection "{\"connection\":{\"name\":\"control\",\"fields\":{$(server '')},\"passwordStore\":\"PASSWORD_STORE_COMMAND\",\"passwordCommand\":[\"printf\",\"%s\\\\n\",\"not-the-password\"]}}"
    connect control
    check "a control whose command prints another password is refused by the database" says "password authentication failed"

    connect_bg prod first
    prompt=$(window .)
    check "the agent's cache empty, a graphical pinentry rose: $(windows | grep "^$prompt " | cut -d' ' -f2-)" test -n "$prompt"
    shot 1-pinentry
    answer "$prompt" "$passphrase"
    collect first
    check "answered, the connect opens" opened
    check "inside connectTimeout (${timeout_s}s)" within 0 "$timeout_s"
    connect prod
    check "the next connect opens" opened
    check "at once, with no prompt" test "$(windows | wc -l)" = 0

    pinentry /usr/bin/pinentry-tty
    connect prod
    check "with pinentry-tty, the connect fails at once with gpg's words" says "decryption failed: Operation cancelled"
    pinentry /usr/bin/pinentry-curses
    connect prod
    check "with pinentry-curses, the same" says "decryption failed: No such file or directory"

    pinentry /usr/bin/pinentry-gnome3
    connect_bg prod late
    prompt=$(window .)
    check "the cache emptied again, the pinentry rose" test -n "$prompt"
    collect late
    check "unanswered, the connect failed when connectTimeout (${timeout_s}s) ended" within "$timeout_s" $((timeout_s + 2))
    check "it says the command had not finished" says "it had not finished when the connect timeout ended"
    prompt=$(window . 5)
    check "the pinentry stays up" test -n "$prompt"
    check "and gpg with it, though pass was stopped" running gpg
    shot 2-after-timeout
    connect_bg prod behind
    sleep 2
    check "a connect behind it raises no second pinentry" test "$(windows | wc -l)" = 1
    shot 3-connect-behind
    collect behind
    check "and fails the same way" says "it had not finished when the connect timeout ended"
    prompt=$(window .)
    answer "$prompt" "$passphrase"
    check "answered late, the pinentry closes" eventually closed "$prompt"
    check "and both gpg end" eventually stopped gpg
    shot 4-answered-late
    connect prod
    check "the next connect opens: the late answer counted" opened
    check "with no prompt" test "$(windows | wc -l)" = 0
}

case $scenario in
gnome | kwallet) "$scenario" ;;
pass) pass_command ;;
*)
    say "unknown scenario $scenario"
    exit 2
    ;;
esac
exit $failed
