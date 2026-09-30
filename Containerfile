# Global build arguments
ARG SUNSHINE_VERSION=v2025.923.33222
ARG SUNSHINE_OS=ubuntu-24.04

# Multi-stage build to compile Wingo without polluting the final image
FROM golang:latest AS builder
ENV CGO_ENABLED=0
RUN go install github.com/BurntSushi/wingo@latest && \
    go install github.com/BurntSushi/wingo/wingo-cmd@latest && \
    git clone --depth=1 https://github.com/BurntSushi/wingo.git /wingo-src

# Use the official Sunshine image for Ubuntu 24.04
FROM lizardbyte/sunshine:${SUNSHINE_VERSION}-${SUNSHINE_OS}

# Avoid interactive prompts during apt
ENV DEBIAN_FRONTEND=noninteractive

# Switch to root to install packages
USER root

# Disable dpkg language excluder to allow installing Japanese translations
RUN rm -f /etc/dpkg/dpkg.cfg.d/excludes

# Install dependencies: X11 dummy driver, desktop environment utilities, PulseAudio, and Steam
# Steam requires i386 architecture
RUN dpkg --add-architecture i386 && \
    apt-get update && \
    apt-get install -y --no-install-recommends \
        xserver-xorg-video-dummy \
        xserver-xorg-input-evdev \
        xserver-xorg-input-libinput \
        x11-xserver-utils \
        tint2 \
        pcmanfm \
        lxterminal \
        pulseaudio \
        dbus \
        sudo \
        software-properties-common \
        curl \
        wget \
        ca-certificates \
        fonts-noto-cjk \
        fonts-dejavu-core \
        fonts-mplus \
        fonts-ipaexfont \
        papirus-icon-theme \
        fcitx5 \
        fcitx5-mozc \
        dbus-x11 \
        locales && \
    # Install Steam
    add-apt-repository multiverse && \
    apt-get update && \
    apt-get install -y steam && \
    # Clean up
    apt-get clean && \
    rm -rf /var/lib/apt/lists/*

# Copy Wingo binaries from builder stage
COPY --from=builder /go/bin/wingo /usr/local/bin/wingo
COPY --from=builder /go/bin/wingo-cmd /usr/local/bin/wingo-cmd

# Copy Wingo assets and system-wide default configuration
COPY --from=builder /wingo-src/data/ /usr/share/wingo/
COPY --from=builder /wingo-src/config/ /etc/xdg/wingo/

# Create system font compatibility link for Wingo and rebuild font cache
RUN mkdir -p /usr/share/fonts && \
    ln -s /usr/share/fonts/truetype/dejavu /usr/share/fonts/TTF && \
    fc-cache -fv

# Install Thorium Browser (Snap-free, highly optimized Chromium fork)
RUN echo "deb [trusted=yes arch=amd64] https://dl.thorium.rocks/debian/ stable main" > /etc/apt/sources.list.d/thorium.list && \
    apt-get update && \
    apt-get install -y thorium-browser && \
    apt-get clean && \
    rm -rf /var/lib/apt/lists/*

# Copy custom default Sunshine applications and icon
COPY desktop.png /usr/share/sunshine/desktop.png
COPY apps.json /usr/share/sunshine/apps.json

# Generate Japanese locale
RUN locale-gen ja_JP.UTF-8
ENV LANG=ja_JP.UTF-8
ENV LANGUAGE=ja_JP:ja
ENV LC_ALL=ja_JP.UTF-8

# Mock zenity to bypass steam-installer prompts
RUN echo '#!/bin/bash\nexit 0' > /usr/local/bin/zenity && \
    chmod +x /usr/local/bin/zenity

# Create gpu-run utility to offload OpenGL/Vulkan rendering to NVIDIA GPU
RUN echo '#!/bin/bash\nexport __NV_PRIME_RENDER_OFFLOAD=1\nexport __GLX_VENDOR_LIBRARY_NAME=nvidia\nexport __VK_LAYER_NV_optimus=NVIDIA_only\nexec "$@"' > /usr/local/bin/gpu-run && \
    chmod +x /usr/local/bin/gpu-run

# Add dummy X server configuration
COPY xorg.conf /etc/X11/xorg.conf

# Add the entrypoint script
COPY entrypoint.sh /opt/bin/entrypoint.sh
RUN chmod +x /opt/bin/entrypoint.sh

# Ensure the sunshine user exists and has a home directory (or use whatever user lizardbyte/sunshine uses)
# We will use the default user from the sunshine image or run as root/specified user.
# The lizardbyte sunshine docker container uses PUID/PGID at runtime to set permissions.
ENV DISPLAY=:0

# Expose Sunshine ports
# Web UI
EXPOSE 47990/tcp
# Video/Audio/Control
EXPOSE 47984-47989/tcp
# Expose Sunshine input ports
EXPOSE 48010/tcp
EXPOSE 47998-48000/udp

# Set the entrypoint
ENTRYPOINT ["/opt/bin/entrypoint.sh"]
