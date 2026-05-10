# Headless Sunshine Server for Podman

This project provides a minimal container setup to run [Sunshine](https://github.com/LizardByte/Sunshine) (Documentation: https://app.lizardbyte.dev/Sunshine/) (a self-hosted game stream host for Moonlight) in a completely headless environment (no monitor, keyboard, or mouse connected). It uses an X11 dummy video driver and Openbox to create a virtual display, making it perfect for streaming to clients like Moonlight. Steam is also pre-installed.

## Prerequisites

- **Podman**: Make sure Podman is installed on your host.
- **NVIDIA GPU**: The host system must have the NVIDIA drivers installed.
- **NVIDIA Container Toolkit (CDI)**: Ensure your Podman is configured to pass through NVIDIA GPUs (e.g., via CDI).
- **uinput**: The `uinput` kernel module must be loaded on the host to allow Sunshine to emulate gamepads, keyboards, and mice.

### Loading `uinput` on the Host

You can load the module manually:
```bash
sudo modprobe uinput
```

To load it automatically on boot, add it to your modules configuration:
```bash
echo "uinput" | sudo tee /etc/modules-load.d/uinput.conf
```

Ensure the user running the Podman container has read/write permissions to `/dev/uinput`. You can create a udev rule for this on the host:
```bash
echo 'KERNEL=="uinput", MODE="0660", GROUP="your_podman_group"' | sudo tee /etc/udev/rules.d/99-uinput.rules
sudo udevadm control --reload-rules
sudo udevadm trigger
```

## Building the Image

Build the container image using the provided `Containerfile`:

```bash
podman build -t headless-sunshine -f Containerfile .
```

## Running the Container

You can run the container using `podman run`. Make sure to pass the GPU, `uinput` device, and set the appropriate environment variables.

### Example `podman run` command:

```bash
podman run -d \
  --name=headless-sunshine \
  --restart=unless-stopped \
  --userns=keep-id \
  --device nvidia.com/gpu=all \
  --device /dev/uinput:/dev/uinput:rwm \
  --cap-add=SYS_ADMIN \
  --ipc=host \
  -e PUID=$(id -u) \
  -e PGID=$(id -g) \
  -e TZ=Asia/Tokyo \
  -v /path/to/your/sunshine/config:/config \
  -v /path/to/your/steam/data:/home/sunshine/.local/share/Steam \
  -p 47990:47990/tcp \
  -p 47984-47989:47984-47989/tcp \
  -p 48010:48010/tcp \
  -p 47998-48000:47998-48000/udp \
  headless-sunshine
```

### Important Parameters

- `--device nvidia.com/gpu=all` or `--device /dev/dri`: Passes the GPU to the container for hardware acceleration. Adjust based on your Podman CDI setup for NVIDIA.
- `--device /dev/uinput:/dev/uinput:rwm` and `--cap-add=SYS_ADMIN`: Allows Sunshine to create virtual input devices (gamepad, mouse, keyboard) for the Moonlight client.
- `-v /path/to/your/sunshine/config:/config`: Persistent storage for Sunshine's configuration and pairing data.
- `-v /path/to/your/steam/data:/home/sunshine/.local/share/Steam`: Persistent storage for Steam games and data (adjust the path inside the container depending on the user Sunshine runs as).

## Connecting with Moonlight

1. Once the container is running, navigate to `https://<your-server-ip>:47990` in your web browser. Note that it uses HTTPS, so you may need to bypass the self-signed certificate warning.
2. Follow the initial setup to set a username and password for the Sunshine Web UI.
3. Open Moonlight on your client device (e.g., Windows PC).
4. Add a PC manually using your server's IP address.
5. Moonlight will display a PIN. Enter this PIN in the Sunshine Web UI under the "PIN" tab to pair the devices.
6. You can now launch Steam or the desktop from Moonlight!

## Customizing the Display Resolution

The default resolution of the virtual display is `1920x1080`. If you wish to change this, edit the `xorg.conf` file before building the image, specifically the `Modes "1920x1080"` line, to match your desired resolution (e.g., `Modes "2560x1440"`).
