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

# Optimize LXPanel template (remove pager/cpu monitor, center align, request dynamic width for modern floating glass Dock)
if [ -f /etc/xdg/lxpanel/default/panels/panel ]; then
    # 1. Remove the virtual desktop pager plugin
    perl -0777 -pe 's/Plugin \{\s*type = pager\s*\}\n//g' -i /etc/xdg/lxpanel/default/panels/panel
    
    # 2. Remove the CPU monitor plugin
    perl -0777 -pe 's/Plugin \{\s*type = cpu\s*\}\n//g' -i /etc/xdg/lxpanel/default/panels/panel
    
    # 3. Transform the taskbar into a large, floating, semi-transparent macOS-style Dark Acrylic Dock
    sed -i 's/allign=left/allign=center/' /etc/xdg/lxpanel/default/panels/panel
    sed -i 's/margin=0/margin=10/' /etc/xdg/lxpanel/default/panels/panel
    sed -i 's/widthtype=percent/widthtype=request/' /etc/xdg/lxpanel/default/panels/panel
    sed -i 's/height=26/height=72/' /etc/xdg/lxpanel/default/panels/panel
    sed -i '/height=72/a \    iconsize=64' /etc/xdg/lxpanel/default/panels/panel
    sed -i 's/transparent=0/transparent=1/' /etc/xdg/lxpanel/default/panels/panel
    sed -i 's/tintcolor=#000000/tintcolor=#1a1a1a/' /etc/xdg/lxpanel/default/panels/panel
    sed -i 's/alpha=0/alpha=200/' /etc/xdg/lxpanel/default/panels/panel
    sed -i 's/background=1/background=0/' /etc/xdg/lxpanel/default/panels/panel
    perl -0777 -pe 's/type = taskbar\n\s*expand=1/type = taskbar/g' -i /etc/xdg/lxpanel/default/panels/panel
fi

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
    export LANGUAGE=ja_JP:ja
    export LC_ALL=ja_JP.UTF-8
    ORIGINS="${1:-https://localhost:47990}"
    exec sunshine system_tray=disabled "csrf_allowed_origins=${ORIGINS}" "${@:2}"
' -- "sunshine-shell" "$CSRF_ALLOWED_ORIGINS" "$@" &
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

# 3. Now that Xorg has reloaded and bound the uinput devices, start PulseAudio and the Desktop Environment!
su - "$STEAM_USER" -s /bin/bash -c '
    export DISPLAY=:0
    export LANG=ja_JP.UTF-8
    export LANGUAGE=ja_JP:ja
    export LC_ALL=ja_JP.UTF-8
    export __GLX_VENDOR_LIBRARY_NAME=mesa
    export __EGL_VENDOR_LIBRARY_FILENAMES=/usr/share/glvnd/egl_vendor.d/50_mesa.json
    
    # Set premium Japanese font (M+ 1c) for GTK2 and GTK3 applications
    mkdir -p "$HOME/.config/gtk-3.0"
    cat <<EOF > "$HOME/.config/gtk-3.0/settings.ini"
[Settings]
gtk-font-name=M+ 1c 11
EOF

    cat <<EOF > "$HOME/.gtkrc-2.0"
gtk-font-name="M+ 1c 11"
EOF

    # Enforce PCManFM desktop icons auto-alignment to a clean grid (read-only to disable free dragging)
    mkdir -p "$HOME/.config/pcmanfm/default"
    rm -f "$HOME/.config/pcmanfm/default/desktop-items-0.conf"
    cat <<EOF > "$HOME/.config/pcmanfm/default/desktop-items-0.conf"
[*]
wallpaper_mode=color
wallpaper_common=1
desktop_bg=#000000
desktop_fg=#ffffff
desktop_shadow=#000000
desktop_font=M+ 1c 12
show_wm_menu=0
sort=name;ascending;
show_documents=0
show_trash=0
show_mounts=0
EOF
    chmod 444 "$HOME/.config/pcmanfm/default/desktop-items-0.conf"

    # Initialize/overwrite Sunshine apps configuration
    mkdir -p "$HOME/.config/sunshine"
    cp -f /usr/share/sunshine/apps.json "$HOME/.config/sunshine/apps.json"

    # Start PulseAudio
    pulseaudio --start --exit-idle-time=-1 --system=false

    # Create Desktop directory and shortcuts if not exists
    mkdir -p "$HOME/Desktop"
    
    # Steam Shortcut
    if [ ! -f "$HOME/Desktop/steam.desktop" ]; then
        cat <<EOF > "$HOME/Desktop/steam.desktop"
[Desktop Entry]
Name=Steam
Comment=Play games on Steam
Exec=steam -cef-disable-gpu -cef-disable-gpu-compositing
Icon=steam
Terminal=false
Type=Application
Categories=Game;
EOF
        chmod +x "$HOME/Desktop/steam.desktop"
    fi

    # Thorium Browser Shortcut
    if [ ! -f "$HOME/Desktop/thorium.desktop" ]; then
        cat <<EOF > "$HOME/Desktop/thorium.desktop"
[Desktop Entry]
Name=Thorium Browser
Comment=Fastest Browser on Earth (AVX2 Optimized)
Exec=gpu-run thorium-browser
Icon=thorium-browser
Terminal=false
Type=Application
Categories=Network;WebBrowser;
EOF
        chmod +x "$HOME/Desktop/thorium.desktop"
    fi

    # Terminal Shortcut
    if [ ! -f "$HOME/Desktop/lxterminal.desktop" ]; then
        cat <<EOF > "$HOME/Desktop/lxterminal.desktop"
[Desktop Entry]
Name=Terminal
Comment=Use the command line
Exec=lxterminal
Icon=lxterminal
Terminal=false
Type=Application
Categories=System;Utility;TerminalEmulator;
EOF
        chmod +x "$HOME/Desktop/lxterminal.desktop"
    fi

    # Configure PCManFM to launch executables immediately without prompting
    mkdir -p "$HOME/.config/libfm"
    if [ ! -f "$HOME/.config/libfm/libfm.conf" ]; then
        cat <<EOF > "$HOME/.config/libfm/libfm.conf"
[config]
quick_exec=1
EOF
    else
        if ! grep -q "quick_exec" "$HOME/.config/libfm/libfm.conf"; then
            echo "quick_exec=1" >> "$HOME/.config/libfm/libfm.conf"
        else
            sed -i 's/quick_exec=.*/quick_exec=1/' "$HOME/.config/libfm/libfm.conf"
        fi
    fi

    # Start the desktop panel (start menu, taskbar)
    lxpanel &
    
    # Start the desktop file manager (manages desktop icons)
    pcmanfm --desktop &

    # Create compatibility link for Wingo relative theme assets if not exists
    if [ ! -e "$HOME/data" ]; then
        ln -s /usr/share/wingo "$HOME/data"
    fi

    # Create wingo config if it does not exist
    if [ ! -d "$HOME/.config/wingo" ]; then
        wingo --write-config || true
    fi

    # Start the lightweight window manager in the foreground to keep the session alive
    exec wingo
' &
DESKTOP_PID=$!

# Handle SIGTERM/SIGINT by forwarding them to the background processes
trap 'kill -TERM $XORG_PID $SUNSHINE_PID $DESKTOP_PID 2>/dev/null' TERM INT

# Wait for the main background processes to keep container alive
wait $SUNSHINE_PID $XORG_PID
