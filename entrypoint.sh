#!/bin/bash
set -e

# Extract PUID and PGID, default to 1000 if not set
USER_ID=${PUID:-1000}
GROUP_ID=${PGID:-1000}

# Define user
STEAM_USER="sunshine_user"

# Check if user exists, if not create
if ! id -u "$STEAM_USER" >/dev/null 2>&1; then
    groupadd -g "$GROUP_ID" "$STEAM_USER" || true
    useradd -u "$USER_ID" -g "$GROUP_ID" -m -s /bin/bash "$STEAM_USER" || true
fi

# Ensure /run/pulse permissions
if [ ! -d /run/pulse ]; then
    mkdir -p /run/pulse
    chown -R "$STEAM_USER":"$STEAM_USER" /run/pulse || true
fi

# Start dbus
service dbus start || true

# Start X11 with dummy driver in the background (as root, or we can use the user, but typically Xorg dummy can run as root)
export DISPLAY=:0
Xorg -noreset +extension GLX +extension RANDR +extension RENDER -logfile /tmp/xorg.log -config /etc/X11/xorg.conf :0 &
sleep 2

# Give the user access to the X server
xhost +local: || true

# Start PulseAudio, Window Manager, Steam, and Sunshine as the non-root user
su - "$STEAM_USER" -c "
    export DISPLAY=:0
    # Start PulseAudio
    pulseaudio --start --exit-idle-time=-1 --system=false

    # Start a lightweight window manager
    openbox-session &
    sleep 1

    # Start Steam in the background
    steam -silent &
    sleep 5

    # Execute sunshine
    exec sunshine \"$@\"
"
