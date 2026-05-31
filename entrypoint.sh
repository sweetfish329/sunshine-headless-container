#!/bin/bash
set -e

# Extract PUID and PGID, default to 1000 if not set
USER_ID=${PUID:-1000}
GROUP_ID=${PGID:-1000}

# Check if a user with $USER_ID already exists
EXISTING_USER=$(getent passwd "$USER_ID" | cut -d: -f1)

if [ -n "$EXISTING_USER" ]; then
    STEAM_USER="$EXISTING_USER"
else
    STEAM_USER="sunshine_user"
    # Check if a group with $GROUP_ID already exists
    EXISTING_GROUP=$(getent group "$GROUP_ID" | cut -d: -f1)
    if [ -z "$EXISTING_GROUP" ]; then
        groupadd -g "$GROUP_ID" "$STEAM_USER" || true
    fi
    useradd -u "$USER_ID" -g "$GROUP_ID" -m -s /bin/bash "$STEAM_USER" || true
fi

# Ensure all files in home directory are owned by the steam user
chown -R "$STEAM_USER":"$GROUP_ID" "/home/$STEAM_USER" || true


# Ensure /run/pulse permissions
if [ ! -d /run/pulse ]; then
    mkdir -p /run/pulse
    chown -R "$STEAM_USER":"$GROUP_ID" /run/pulse || true
fi

# Start dbus
service dbus start || true

# Start X11 with dummy driver in the background
export DISPLAY=:0
export __GLX_VENDOR_LIBRARY_NAME=mesa
export __EGL_VENDOR_LIBRARY_FILENAMES=/usr/share/glvnd/egl_vendor.d/50_mesa.json
Xorg -noreset +extension GLX +extension RANDR +extension RENDER -logfile /tmp/xorg.log -config /etc/X11/xorg.conf :0 &
XORG_PID=$!
sleep 2

# Give the user access to the X server
xhost +local: || true

# 1. Start Sunshine in the background so it immediately creates uinput virtual mouse/keyboard
su - "$STEAM_USER" -s /bin/bash -c '
    export DISPLAY=:0
    export LANG=ja_JP.UTF-8
    export LC_ALL=ja_JP.UTF-8
    ORIGINS="${1:-https://localhost:47990}"
    exec sunshine system_tray=disabled "csrf_allowed_origins=${ORIGINS}" "${@:2}"
' -- "$CSRF_ALLOWED_ORIGINS" "$@" &
SUNSHINE_PID=$!

# 2. Wait up to 10 seconds for Sunshine to successfully register the virtual devices
for i in $(seq 1 10); do
    if grep -q "passthrough" /sys/class/input/event*/device/name 2>/dev/null; then
        sleep 1 # Give it another second to fully initialize
        echo "Virtual input devices detected! Triggering Xorg SIGHUP reload..."
        kill -HUP $XORG_PID || true
        break
    fi
    sleep 1
done

# 3. Now that Xorg has reloaded and bound the uinput devices, start PulseAudio, Openbox, and Steam!
su - "$STEAM_USER" -s /bin/bash -c '
    export DISPLAY=:0
    export LANG=ja_JP.UTF-8
    export LC_ALL=ja_JP.UTF-8
    export __GLX_VENDOR_LIBRARY_NAME=mesa
    export __EGL_VENDOR_LIBRARY_FILENAMES=/usr/share/glvnd/egl_vendor.d/50_mesa.json
    
    # Start PulseAudio
    pulseaudio --start --exit-idle-time=-1 --system=false

    # Start a lightweight window manager
    openbox-session &
    sleep 1

    # Start Steam in the background (runs silently and re-uses existing Xorg connection)
    exec steam -silent -cef-disable-gpu -cef-disable-gpu-compositing
' &
STEAM_PID=$!

# Handle SIGTERM/SIGINT by forwarding them to the background processes
trap 'kill -TERM $XORG_PID $SUNSHINE_PID $STEAM_PID 2>/dev/null' TERM INT

# Wait for the main background processes to keep container alive
wait $SUNSHINE_PID $XORG_PID
