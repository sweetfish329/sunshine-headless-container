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
USER_HOME="/home/$STEAM_USER"
chown -R "$STEAM_USER":"$GROUP_ID" "$USER_HOME" || true

# Ensure a default custom desktop icon exists at ~/sunshine_desktop.png if the user hasn't provided one
if [ ! -f "$USER_HOME/sunshine_desktop.png" ]; then
    cp -f /usr/share/sunshine/desktop.png "$USER_HOME/sunshine_desktop.png" || true
    chown "$STEAM_USER":"$GROUP_ID" "$USER_HOME/sunshine_desktop.png" || true
fi

# Sync apps.json to the mounted config folder if it exists, substituting @HOME@ with the real home path
if [ -d /config ] || [ -e /config ]; then
    mkdir -p /config
    cp -f /usr/share/sunshine/apps.json /config/apps.json || true
    sed -i "s|@HOME@|$USER_HOME|g" /config/apps.json || true
    chown -R "$USER_ID":"$GROUP_ID" /config || true
fi


# Ensure /run/pulse permissions
if [ ! -d /run/pulse ]; then
    mkdir -p /run/pulse
    chown -R "$STEAM_USER":"$GROUP_ID" /run/pulse || true
fi

# Start dbus
service dbus start || true

# LXPanel is replaced by Tint2, no template optimization is needed.

# Create desktop-start and desktop-stop helper utilities
cat <<'EOF' > /usr/local/bin/desktop-start
#!/bin/bash
export DISPLAY=:0
pgrep tint2 >/dev/null || (setsid tint2 &)
pgrep -f 'pcmanfm --desktop' >/dev/null || (setsid pcmanfm --desktop &)
exit 0
EOF
chmod +x /usr/local/bin/desktop-start

cat <<'EOF' > /usr/local/bin/desktop-stop
#!/bin/bash
export DISPLAY=:0
pkill tint2 || true
pkill -f 'pcmanfm --desktop' || true
xsetroot -solid '#000000' || true
exit 0
EOF
chmod +x /usr/local/bin/desktop-stop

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
    export GTK_IM_MODULE=fcitx
    export QT_IM_MODULE=fcitx
    export XMODIFIERS=@im=fcitx
    export INPUT_METHOD=fcitx
    ORIGINS="${1:-https://localhost:47990}"
    exec sunshine system_tray=disabled "csrf_allowed_origins=${ORIGINS}" "${@:2}"
' -- "sunshine-shell" "$CSRF_ALLOWED_ORIGINS" "$@" &
SUNSHINE_PID=$!

# 2. Wait up to 10 seconds for Sunshine to successfully register the virtual devices
for i in $(seq 1 10); do
    if grep -qiE "passthrough|virtualhid|sunshine" /sys/class/input/event*/device/name 2>/dev/null || grep -qiE "libvirtualhid" /sys/class/input/event*/device/phys 2>/dev/null; then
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
    export GTK_IM_MODULE=fcitx
    export QT_IM_MODULE=fcitx
    export XMODIFIERS=@im=fcitx
    export INPUT_METHOD=fcitx
    export __GLX_VENDOR_LIBRARY_NAME=mesa
    export __EGL_VENDOR_LIBRARY_FILENAMES=/usr/share/glvnd/egl_vendor.d/50_mesa.json
    
    # Set premium Japanese font (M+ 1c) and Papirus icon theme for GTK2 and GTK3 applications
    mkdir -p "$HOME/.config/gtk-3.0"
    cat <<EOF > "$HOME/.config/gtk-3.0/settings.ini"
[Settings]
gtk-font-name=M+ 1c 11
gtk-icon-theme-name=Papirus-Dark
EOF

    cat <<EOF > "$HOME/.gtkrc-2.0"
gtk-font-name="M+ 1c 11"
gtk-icon-theme-name="Papirus-Dark"
EOF

    # Configure Fcitx5 to enable Mozc (Japanese input) by default
    mkdir -p "$HOME/.config/fcitx5"
    cat <<EOF > "$HOME/.config/fcitx5/profile"
[Groups/0]
Name=Default
Default Layout=us
DefaultIM=keyboard-us

[Groups/0/Items/0]
Name=keyboard-us
Layout=

[Groups/0/Items/1]
Name=mozc
Layout=
EOF

    # Start the Japanese input method (Fcitx5)
    fcitx5 -d &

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
    sed -i "s|@HOME@|$HOME|g" "$HOME/.config/sunshine/apps.json" || true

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

    # File Manager Shortcut
    if [ ! -f "$HOME/Desktop/pcmanfm.desktop" ]; then
        cat <<EOF > "$HOME/Desktop/pcmanfm.desktop"
[Desktop Entry]
Name=File Manager
Name[ja]=ファイルマネージャ
Comment=Browse files
Exec=pcmanfm
Icon=system-file-manager
Terminal=false
Type=Application
Categories=System;Utility;
EOF
        chmod +x "$HOME/Desktop/pcmanfm.desktop"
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

    # Create a stunning premium glassmorphic Tint2 Dock configuration
    mkdir -p "$HOME/.config/tint2"
    cat <<EOF > "$HOME/.config/tint2/tint2rc"
# Tint2 config file for a high-end macOS-style glassmorphic Dock

# --- Backgrounds ---
# Background 1: Main Panel container (semi-translucent glass with fine white border)
rounded = 20
border_width = 1
border_sides = TBLR
border_color = #ffffff 40
background_color = #141414 180

# Background 2: Active Task button (sleek bottom white active indicator line)
rounded = 0
border_width = 3
border_sides = B
border_color = #ffffff 200
background_color = #000000 0

# Background 3: Running Task button (subtle bottom line indicator)
rounded = 0
border_width = 1
border_sides = B
border_color = #ffffff 80
background_color = #000000 0

# Background 4: Launcher container (fully transparent)
rounded = 0
border_width = 0
background_color = #000000 0

# --- Panel ---
panel_items = LT
panel_position = bottom center horizontal
panel_size = 0 72
panel_shrink = 1
panel_margin = 0 16
panel_padding = 12 8 8
panel_background_id = 1
panel_layer = normal
panel_monitor = all

# --- Taskbar ---
taskbar_mode = single_desktop
taskbar_hide_if_empty = 0
taskbar_padding = 8 0 8
taskbar_background_id = 0
taskbar_active_background_id = 0
taskbar_name = 0
taskbar_hide_inactive_tasks = 0

# --- Tasks ---
task_icon = 1
task_text = 0
task_centered = 1
task_width = 72
task_padding = 6 6 6
task_background_id = 3
task_active_background_id = 2
task_normal_background_id = 3
task_urgent_background_id = 3
task_icon_asb = 100 0 0
task_active_icon_asb = 100 0 0

# --- Launcher ---
launcher_padding = 8 0 8
launcher_background_id = 4
launcher_icon_asb = 100 0 0
launcher_tooltip = 1
launcher_item_app = $HOME/Desktop/thorium.desktop
launcher_item_app = $HOME/Desktop/pcmanfm.desktop
launcher_item_app = $HOME/Desktop/steam.desktop
launcher_item_app = $HOME/Desktop/lxterminal.desktop
EOF

    # Tint2 and PCManFM will be dynamically launched/stopped by Sunshine prep-cmd scripts.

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
