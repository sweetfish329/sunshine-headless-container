# Headless Sunshine Server for Podman (NVIDIA Hardware-Accelerated)

A self-contained, headless [Sunshine](https://github.com/LizardByte/Sunshine) game streaming & desktop container designed for **rootless Podman** (with isolated `pasta` networking) and **NVIDIA GPU hardware acceleration (NVENC / Vulkan / DXVK / Proton)** — no physical monitor, keyboard, or mouse required.

---

## Features

- **Unified Go 1.27.5 PID 1 Entrypoint (`CGO_ENABLED=0`, stdlib only):** Manages Xorg, PipeWire, Sunshine, `xfwm4`, `fcitx5`, background Steam preloading, and graceful shutdown from a single static binary.
- **Persistent `uinput` Input Relay for Rootless Podman:** Creates persistent virtual keyboard/mouse/absolute-mouse devices before Xorg starts and relays events from Sunshine's dynamic `libvirtualhid` devices — works cleanly in `--userns=keep-id` with `network=pasta` (no `Network=host` required).
- **Auto NVIDIA Direct Xorg / Dummy Fallback:** Automatically uses headless NVIDIA direct Xorg (`UseDisplayDevice "none"` + NvFBC) on `sm_75+` (RTX) GPUs, and falls back to `dummy` + NVIDIA PRIME offload on older GPUs (e.g. Pascal `sm_61` GTX 1060) or non-NVIDIA hosts.
- **PipeWire Headless Audio:** Runs `pipewire` + `pipewire-pulse` + `wireplumber` with a persistent `headless` null sink and `min-quantum = 512` (48 kHz) to prevent audio xruns/crackling in containers without RTKit.
- **Lightweight Desktop & Window Manager:** Uses `xfwm4 --compositor=off` (zero compositor CPU overhead, proper foreground focus for game launchers over Steam Big Picture), plus PCManFM, Tint2 dock, LXTerminal, and **Thorium Browser** (latest AVX2 release from `gz83/thorium`).
- **Steam & Proton Optimizations:**
  - Preloads Steam silently at container boot (`steam -silent`) so Big Picture opens rapidly.
  - Defaults `PROTON_USE_WOW64=1` so 32-bit Windows games run directly on 64-bit container NVIDIA Vulkan drivers (no 32-bit host NVIDIA libs required).
  - Pins `VK_DRIVER_FILES` / `VK_ICD_FILENAMES` to `nvidia_icd.json` (prevents CPU Lavapipe fallback), enables `PROTON_ENABLE_NVAPI=1`, `DXVK_STATE_CACHE`, 1 GB NVIDIA shader disk cache (`~/.nv`), and `SDL_VIDEODRIVER=x11`.
- **Japanese IME & Fonts:** Pre-configured `ja_JP.UTF-8` locale, `fcitx5-mozc`, and Noto CJK / M+ / IPAex fonts.
- **Latest Sunshine (`master`):** Built on `lizardbyte/sunshine:master-ubuntu-24.04` (supports Compact port profile for MAP-E / port-restricted NAT and Pascal `sm_61` NVENC fallback).

---

## Prerequisites

- **Podman** (rootless supported) or Docker
- **NVIDIA GPU & Proprietary Driver** on the host
- **NVIDIA Container Toolkit (CDI)** configured on the host (`/etc/cdi/nvidia.yaml`)
- **`uinput` & `uhid` kernel modules** loaded on the host

### 1. Load `uinput` and `uhid` on the Host

```bash
sudo modprobe uinput uhid
printf "uinput\nuhid\n" | sudo tee /etc/modules-load.d/uinput.conf
```

### 2. Configure Host udev Rules for Input Devices

```bash
sudo tee /etc/udev/rules.d/99-uinput.rules >/dev/null <<'EOF'
KERNEL=="uinput", SUBSYSTEM=="misc", OPTIONS+="static_node=uinput", MODE="0666"
KERNEL=="uhid", MODE="0666"
SUBSYSTEM=="input", KERNEL=="event*", ATTRS{name}=="Sunshine*", MODE="0666"
SUBSYSTEM=="input", KERNEL=="event*", ATTRS{name}=="libvirtualhid*", MODE="0666"
SUBSYSTEM=="input", KERNEL=="event*", ATTRS{name}=="sunshine-relay-*", MODE="0666"
EOF
sudo udevadm control --reload-rules && sudo udevadm trigger
```

### 3. Allow High-Priority Scheduling (`LimitNICE=-20`, Recommended)

Eliminates `setpriority failed for nice -15: Permission denied` warnings and keeps Sunshine responsive under heavy game/CPU load (replace `1001` with your host user UID):

```bash
sudo mkdir -p /etc/systemd/system/user@1001.service.d
sudo tee /etc/systemd/system/user@1001.service.d/limit-nice.conf >/dev/null <<'EOF'
[Service]
LimitNICE=-20
EOF
sudo systemctl daemon-reload
```
*(Re-login or run `sudo systemctl restart user@1001.service` to apply.)*

---

## Deployment

### `compose.yaml` (Podman / Docker Compose)

```yaml
services:
  headless-sunshine:
    image: ghcr.io/sweetfish329/sunshine-headless-container:latest
    container_name: headless-sunshine
    restart: unless-stopped
    devices:
      - "nvidia.com/gpu=all"
      - "/dev/nvidia-modeset:/dev/nvidia-modeset:rwm" # Required for Vulkan/DXVK presentation
      - "/dev/uinput:/dev/uinput:rwm"
      - "/dev/uhid:/dev/uhid:rwm"
    cap_add:
      - SYS_ADMIN
      - SYS_NICE
    ipc: host
    environment:
      - PUID=1001
      - PGID=1001
      - TZ=Asia/Tokyo
      - CSRF_ALLOWED_ORIGINS=https://localhost:47990,https://yourdomain.com:47990
    volumes:
      - /dev/input:/dev/input:ro
      - /run/udev:/run/udev:ro
      - /path/to/sunshine/config:/config
      - /path/to/sunshine/steam:/home/lizard/.steam
      - /path/to/sunshine/cache:/home/lizard/.cache
      - /path/to/sunshine/nv:/home/lizard/.nv
    ports:
      - "47990:47990/tcp"
      - "47984-47989:47984-47989/tcp"
      - "48010:48010/tcp"
      - "47998-48000:47998-48000/udp"
```

### Rootless Podman CLI Example

```bash
podman run -d \
  --name=sunshine \
  --restart=unless-stopped \
  --userns=keep-id \
  --group-add keep-groups \
  --security-opt label=disable \
  --device nvidia.com/gpu=all \
  --device /dev/nvidia-modeset:/dev/nvidia-modeset:rwm \
  --device /dev/uinput:/dev/uinput:rwm \
  --device /dev/uhid:/dev/uhid:rwm \
  --cap-add=SYS_ADMIN \
  --cap-add=SYS_NICE \
  --ipc=host \
  -e PUID=$(id -u) \
  -e PGID=$(id -g) \
  -e TZ=Asia/Tokyo \
  -e CSRF_ALLOWED_ORIGINS="https://localhost:47990" \
  -v /dev/input:/dev/input:ro \
  -v /run/udev:/run/udev:ro \
  -v /path/to/sunshine/config:/config \
  -v /path/to/sunshine/steam:/home/lizard/.steam \
  -v /path/to/sunshine/cache:/home/lizard/.cache \
  -v /path/to/sunshine/nv:/home/lizard/.nv \
  -p 0.0.0.0:47990:47990/tcp \
  -p 0.0.0.0:47984-47989:47984-47989/tcp \
  -p 0.0.0.0:48010:48010/tcp \
  -p 0.0.0.0:47998-48000:47998-48000/udp \
  ghcr.io/sweetfish329/sunshine-headless-container:latest
```

> [!IMPORTANT]
> **Why `/dev/nvidia-modeset` is required:**
> Without `/dev/nvidia-modeset`, the NVIDIA Vulkan driver inside the container cannot query presentation modes for X11/XCB surfaces, causing DXVK swapchain creation to fail with `VK_ERROR_UNKNOWN (-13)`.

---

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `PUID` / `PGID` | `1000` | UID / GID for the container runtime user (`lizard`) |
| `TZ` | *(host/UTC)* | Timezone (e.g. `Asia/Tokyo`) |
| `CSRF_ALLOWED_ORIGINS` | `https://localhost:47990` | Comma-separated origins allowed to access Sunshine Web UI |
| `XORG_DRIVER` | *(auto)* | Force `nvidia` or `dummy` Xorg driver instead of auto-detection (`sm_75+` -> `nvidia`, `< 7.5` -> `dummy`) |
| `SUNSHINE_CAPTURE` | *(auto)* | Optional override for Sunshine `capture=` (e.g. `nvfbc`, `x11`) |
| `PRELOAD_STEAM` | `true` | Set `false` / `0` to disable silent Steam preloading at boot |
| `STEAM_DISABLE_GPU_CEF` | `false` | Set `true` / `1` to disable GPU acceleration for Steam's CEF UI |
| `PROTON_USE_WOW64` | `1` | Run 32-bit Windows games via Proton's 64-bit WoW64 layer |
| `PROTON_ENABLE_NVAPI` | `1` | Enable NVIDIA NVAPI support in Proton |
| `DXVK_STATE_CACHE` | `1` | Persist DXVK state cache under `~/.cache/dxvk` |
| `__GL_SHADER_DISK_CACHE_SIZE` | `1073741824` | NVIDIA shader disk cache size in bytes (1 GB, stored in `~/.nv`) |

---

## Building Locally

```bash
podman build -t localhost/sunshine-headless-container:master -f Containerfile .
```

Build arguments:
- `SUNSHINE_VERSION` (default: `master`)
- `SUNSHINE_OS` (default: `ubuntu-24.04`)
- `THORIUM_ARCH` (default: `AVX2`)

---

## Connecting with Moonlight

1. Open `https://<your-server-ip>:47990` (or your configured Compact profile Web UI port) in a browser and create credentials.
2. Add the server in Moonlight and pair using the **PIN** tab in Sunshine's Web UI.
3. Launch **Desktop** or **STEAM** from Moonlight.

---

## Customizing Fixed Display Resolution

The virtual display boots at a fixed `1920x1080` resolution to ensure compatibility with 16:9 games and avoid mode-switching flickers. To change the default resolution for the `dummy` driver, edit `Modes` in [xorg.conf](xorg.conf) and rebuild.
