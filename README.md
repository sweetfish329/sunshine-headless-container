# Headless Sunshine Server for Podman (NVIDIA Hardware-Accelerated)

This project provides a minimal container setup to run [Sunshine](https://github.com/LizardByte/Sunshine) (a self-hosted game stream host for Moonlight) in a completely headless environment (no monitor, keyboard, or mouse connected). 

It utilizes an X11 dummy video driver and Openbox to create a virtual display, making it perfect for streaming to clients like Moonlight. Steam is pre-installed, and the setup is fully optimized for **NVIDIA GPU hardware acceleration (Vulkan/DXVK/Proton)** and **rootless Podman execution**.

---

## Features & Improvements

- **Full NVIDIA GPU Hardware Acceleration (Vulkan/DXVK):** Fully supports Proton/Steam Play 3D gaming via DXVK/VKD3D by exposing NVIDIA modeset controllers to the container.
- **Automated uinput Hotplugging via Xorg Reload:** Eliminates input detection issues in rootless namespaces. `entrypoint.sh` asynchronously waits for Sunshine's virtual inputs, triggers a clean `Xorg SIGHUP` reload to bind the virtual devices, and launches Steam only after everything is ready.
- **Optimized Steam UI Rendering:** Out-of-the-box Chromium/CEF rendering optimizations (`-cef-disable-gpu -cef-disable-gpu-compositing`) to ensure the Steam UI remains lightweight and responsive on CPU rendering (`Mesa llvmpipe`), saving precious CPU cycles for actual 3D gameplay.
- **Noto CJK Fonts & Locales Support:** Automatically pre-generates Japanese (`ja_JP.UTF-8`) locales and ships with `fonts-noto-cjk` to prevent Steam UI and game text from rendering as garbled boxes (文字化け).

---

## Prerequisites

- **Podman**: Installed on the host (supports rootless mode).
- **NVIDIA GPU & Drivers**: Proprietary drivers installed on the host (e.g., v550+).
- **NVIDIA Container Toolkit (CDI)**: Configured on the host to expose GPU devices to Podman.
- **uinput & uhid**: The `uinput` and `uhid` kernel modules must be loaded on the host to allow Sunshine's `libvirtualhid` backend to emulate gamepad, keyboard, and mouse controls.

### 1. Load `uinput` and `uhid` on the Host

Load the modules manually:
```bash
sudo modprobe uinput uhid
```

To load them automatically on boot, add them to your modules configuration:
```bash
printf "uinput\nuhid\n" | sudo tee /etc/modules-load.d/uinput.conf
```

### 2. Configure Host Udev Rules for Input Perms
Ensure the user running the Podman container has read/write permissions to `/dev/uinput`, `/dev/uhid`, and Sunshine virtual inputs. Create a host-side udev rule:

```bash
echo 'KERNEL=="uinput|uhid", MODE="0660", GROUP="your_podman_group"' | sudo tee /etc/udev/rules.d/99-uinput.rules
sudo udevadm control --reload-rules && sudo udevadm trigger
```

---

## Configuration Files

The project contains a standard `compose.yaml` file for easy deployment.

### `compose.yaml` (Docker / Podman Compose)
```yaml
services:
  headless-sunshine:
    image: ghcr.io/yourusername/sunshine-headless-container:latest
    container_name: headless-sunshine
    restart: unless-stopped
    devices:
      - "nvidia.com/gpu=all"                         # Passes GPU via NVIDIA CDI
      - "/dev/nvidia-modeset:/dev/nvidia-modeset:rwm" # CRITICAL: Enables Vulkan surface/swapchain queries (fixes Proton crash -13)
      - "/dev/uinput:/dev/uinput:rwm"                # Emulated inputs
      - "/dev/uhid:/dev/uhid:rwm"                    # Required for libvirtualhid gamepads
    cap_add:
      - SYS_ADMIN                                    # Required for namespace and device binding
    ipc: host                                        # Improves rendering/X11 performance
    environment:
      - PUID=1000                                    # Run as user UID
      - PGID=1000                                    # Run as user GID
      - TZ=Asia/Tokyo
      - CSRF_ALLOWED_ORIGINS=https://localhost:47990,https://yourdomain.com:47990 # Add your domain here to allow Web UI access
    volumes:
      - /path/to/your/sunshine/config:/config
      - /path/to/your/steam/data:/home/lizard/.steam # Persistent Steam data library path
    ports:
      - "47990:47990/tcp"                            # Web UI
      - "47984-47989:47984-47989/tcp"                # Stream control ports
      - "48010:48010/tcp"
      - "47998-48000:47998-48000/udp"                # Video & Audio ports
```

---

## Building the Image

Build the container image using the provided `Containerfile`:

```bash
podman build -t headless-sunshine -f Containerfile .
```

---

## Running the Container (CLI Example)

If you prefer to run the container using `podman run` instead of Compose, make sure to map the `/dev/nvidia-modeset` device and set permissions correctly:

```bash
podman run -d \
  --name=headless-sunshine \
  --restart=unless-stopped \
  --userns=keep-id \
  --device nvidia.com/gpu=all \
  --device /dev/nvidia-modeset:/dev/nvidia-modeset:rwm \
  --device /dev/uinput:/dev/uinput:rwm \
  --device /dev/uhid:/dev/uhid:rwm \
  --cap-add=SYS_ADMIN \
  --ipc=host \
  -e PUID=$(id -u) \
  -e PGID=$(id -g) \
  -e TZ=Asia/Tokyo \
  -e CSRF_ALLOWED_ORIGINS="https://localhost:47990,https://yourdomain.com:47990" \
  -v /path/to/your/sunshine/config:/config \
  -v /data/podman/containers/sunshine/steam:/home/lizard/.steam \
  -p 47990:47990/tcp \
  -p 47984-47989:47984-47989/tcp \
  -p 48010:48010/tcp \
  -p 47998-48000:47998-48000/udp \
  headless-sunshine
```

> [!IMPORTANT]
> **Why `/dev/nvidia-modeset` is mandatory:**
> Without mounting `/dev/nvidia-modeset`, the NVIDIA Vulkan driver inside the container cannot query presentation modes for X11/XCB surfaces. This causes DXVK to fail swapchain creation with `Presenter: Failed to query present modes: -13` (`VK_ERROR_UNKNOWN`), causing 3D games launched via Steam Play (Proton) to crash instantly on startup.

---

## Connecting with Moonlight

1. Once the container is running, navigate to `https://<your-server-ip>:47990` in your web browser. Note that it uses HTTPS, so you may need to bypass the self-signed certificate warning.
2. Set a username and password for the Sunshine Web UI.
3. Open Moonlight on your client device (e.g., Windows PC, tablet, or phone).
4. Add your server manually using its IP address.
5. Enter the PIN displayed by Moonlight into the Sunshine Web UI under the **PIN** tab.
6. You can now launch Steam or the desktop from Moonlight and enjoy lag-free 3D streaming!

---

## Customizing the Display Resolution

The default resolution of the virtual display is `1920x1080` (Full HD). If you wish to change this, edit the `xorg.conf` file before building the image, specifically the `Modes` line:

```text
SubSection "Display"
    Depth 24
    Modes "2560x1440" "1920x1080" "1280x720"
EndSubSection
```
Then, rebuild the container. Sunshine will automatically capture the display at the desired resolution.
