# Use the official Sunshine image for Ubuntu 24.04
ARG SUNSHINE_VERSION=latest
ARG SUNSHINE_OS=ubuntu-24.04
FROM lizardbyte/sunshine:${SUNSHINE_VERSION}-${SUNSHINE_OS}

# Avoid interactive prompts during apt
ENV DEBIAN_FRONTEND=noninteractive

# Switch to root to install packages
USER root

# Install dependencies: X11 dummy driver, lightweight WM (Openbox), PulseAudio, and Steam
# Steam requires i386 architecture
RUN dpkg --add-architecture i386 && \
    apt-get update && \
    apt-get install -y --no-install-recommends \
        xserver-xorg-video-dummy \
        xserver-xorg-input-evdev \
        xserver-xorg-input-libinput \
        x11-xserver-utils \
        openbox \
        lxpanel \
        pcmanfm \
        lxterminal \
        epiphany-browser \
        pulseaudio \
        dbus \
        sudo \
        software-properties-common \
        curl \
        wget \
        ca-certificates \
        fonts-noto-cjk \
        locales && \
    # Install Steam
    add-apt-repository multiverse && \
    apt-get update && \
    apt-get install -y steam && \
    # Clean up
    apt-get clean && \
    rm -rf /var/lib/apt/lists/*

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
EXPOSE 48010/tcp
EXPOSE 47998-48000/udp

# Set the entrypoint
ENTRYPOINT ["/opt/bin/entrypoint.sh"]
