package main

import (
	"embed"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

//go:embed templates/*
var templatesFS embed.FS

type runtimeUser struct {
	name       string
	uid        uint32
	gid        uint32
	groups     []uint32
	home       string
	runtimeDir string
}

func envUint32(key string, def uint32) uint32 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil {
		return def
	}
	return uint32(n)
}

func resolveUser() (*runtimeUser, error) {
	uid := envUint32("PUID", 1000)
	gid := envUint32("PGID", 1000)

	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		// Ensure group exists
		if _, gerr := user.LookupGroupId(strconv.FormatUint(uint64(gid), 10)); gerr != nil {
			_ = exec.Command("groupadd", "-g", strconv.FormatUint(uint64(gid), 10), "sunshine_user").Run()
		}
		if err := exec.Command("useradd", "-u", strconv.FormatUint(uint64(uid), 10), "-g", strconv.FormatUint(uint64(gid), 10), "-m", "-s", "/bin/bash", "sunshine_user").Run(); err != nil {
			return nil, fmt.Errorf("useradd failed: %w", err)
		}
		u, err = user.LookupId(strconv.FormatUint(uint64(uid), 10))
		if err != nil {
			return nil, fmt.Errorf("lookup created user %d: %w", uid, err)
		}
	}

	var groups []uint32
	if gids, err := u.GroupIds(); err == nil {
		for _, gs := range gids {
			if gn, err := strconv.ParseUint(gs, 10, 32); err == nil {
				groups = append(groups, uint32(gn))
			}
		}
	}

	home := u.HomeDir
	if home == "" {
		home = filepath.Join("/home", u.Username)
	}
	return &runtimeUser{
		name:       u.Username,
		uid:        uid,
		gid:        gid,
		groups:     groups,
		home:       home,
		runtimeDir: fmt.Sprintf("/run/user/%d", uid),
	}, nil
}

func chownRecursive(root string, uid, gid int) {
	skipDirs := map[string]bool{
		filepath.Join(root, ".steam"): true,
		filepath.Join(root, ".cache"): true,
		filepath.Join(root, ".nv"):    true,
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		// Skip walking large persistent trees when ownership already matches
		if d.IsDir() && skipDirs[path] {
			if info, serr := d.Info(); serr == nil {
				if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) == uid && int(st.Gid) == gid {
					return filepath.SkipDir
				}
			}
		}
		_ = os.Lchown(path, uid, gid)
		return nil
	})
}

func writeFileOwned(path string, data []byte, perm os.FileMode, uid, gid int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	_ = os.Remove(path)
	if err := os.WriteFile(path, data, perm); err != nil {
		return err
	}
	return os.Chown(path, uid, gid)
}

func mustTemplate(name string) []byte {
	b, err := templatesFS.ReadFile("templates/" + name)
	if err != nil {
		panic(fmt.Sprintf("missing embedded template %s: %v", name, err))
	}
	return b
}

func syncAppsJSON(dst, userHome string, uid, gid int) {
	raw, err := os.ReadFile("/usr/share/sunshine/apps.json")
	if err != nil {
		log.Printf("[setup] warning: read /usr/share/sunshine/apps.json: %v", err)
		return
	}
	content := strings.ReplaceAll(string(raw), "@HOME@", userHome)
	if err := writeFileOwned(dst, []byte(content), 0644, uid, gid); err != nil {
		log.Printf("[setup] warning: write %s: %v", dst, err)
	}
}

func setupSystemAndUser(ru *runtimeUser) {
	uid, gid := int(ru.uid), int(ru.gid)

	// Ensure home directory exists & owned
	_ = os.MkdirAll(ru.home, 0755)
	chownRecursive(ru.home, uid, gid)

	// Default custom desktop icon
	iconDst := filepath.Join(ru.home, "sunshine_desktop.png")
	if _, err := os.Stat(iconDst); os.IsNotExist(err) {
		if data, err := os.ReadFile("/usr/share/sunshine/desktop.png"); err == nil {
			_ = writeFileOwned(iconDst, data, 0644, uid, gid)
		}
	}

	// Sync /config/apps.json
	if _, err := os.Stat("/config"); err == nil {
		syncAppsJSON("/config/apps.json", ru.home, uid, gid)
		chownRecursive("/config", uid, gid)
	}

	// Ensure XDG_RUNTIME_DIR for PipeWire and session sockets
	_ = os.MkdirAll(ru.runtimeDir, 0700)
	_ = os.Chmod(ru.runtimeDir, 0700)
	_ = os.Chown(ru.runtimeDir, uid, gid)

	// Ensure persistent DXVK shader cache directory exists
	dxvkCache := filepath.Join(ru.home, ".cache/dxvk")
	_ = os.MkdirAll(dxvkCache, 0755)
	_ = os.Chown(dxvkCache, uid, gid)

	// Install helper utilities
	_ = os.WriteFile("/usr/local/bin/desktop-start", mustTemplate("desktop-start"), 0755)
	_ = os.WriteFile("/usr/local/bin/desktop-stop", mustTemplate("desktop-stop"), 0755)

	// GTK2 / GTK3 themes & Japanese font
	_ = writeFileOwned(filepath.Join(ru.home, ".config/gtk-3.0/settings.ini"), mustTemplate("gtk3-settings.ini"), 0644, uid, gid)
	_ = writeFileOwned(filepath.Join(ru.home, ".gtkrc-2.0"), mustTemplate("gtkrc-2.0"), 0644, uid, gid)

	// Fcitx5 Mozc profile
	_ = writeFileOwned(filepath.Join(ru.home, ".config/fcitx5/profile"), mustTemplate("fcitx5-profile"), 0644, uid, gid)

	// PipeWire headless audio stability (avoid xruns/crackling in containers without RTKit)
	_ = writeFileOwned(filepath.Join(ru.home, ".config/pipewire/pipewire.conf.d/99-sunshine.conf"), mustTemplate("pipewire-sunshine.conf"), 0644, uid, gid)
	_ = writeFileOwned(filepath.Join(ru.home, ".config/pipewire/pipewire-pulse.conf.d/99-sunshine.conf"), mustTemplate("pipewire-pulse-sunshine.conf"), 0644, uid, gid)

	// PCManFM desktop grid (read-only)
	_ = writeFileOwned(filepath.Join(ru.home, ".config/pcmanfm/default/desktop-items-0.conf"), mustTemplate("desktop-items-0.conf"), 0444, uid, gid)

	// Sunshine apps.json inside user home
	syncAppsJSON(filepath.Join(ru.home, ".config/sunshine/apps.json"), ru.home, uid, gid)

	// Desktop shortcuts (only if not already present)
	desktopDir := filepath.Join(ru.home, "Desktop")
	_ = os.MkdirAll(desktopDir, 0755)
	_ = os.Chown(desktopDir, uid, gid)
	for _, name := range []string{"steam.desktop", "thorium.desktop", "lxterminal.desktop", "pcmanfm.desktop"} {
		dst := filepath.Join(desktopDir, name)
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			_ = writeFileOwned(dst, mustTemplate(name), 0755, uid, gid)
		}
	}

	// PCManFM quick_exec=1
	libfmPath := filepath.Join(ru.home, ".config/libfm/libfm.conf")
	if raw, err := os.ReadFile(libfmPath); err != nil {
		_ = writeFileOwned(libfmPath, []byte("[config]\nquick_exec=1\n"), 0644, uid, gid)
	} else {
		s := string(raw)
		if !strings.Contains(s, "quick_exec") {
			s += "\nquick_exec=1\n"
		} else {
			lines := strings.Split(s, "\n")
			for i, l := range lines {
				if strings.HasPrefix(strings.TrimSpace(l), "quick_exec=") {
					lines[i] = "quick_exec=1"
				}
			}
			s = strings.Join(lines, "\n")
		}
		_ = writeFileOwned(libfmPath, []byte(s), 0644, uid, gid)
	}

	// Tint2 glassmorphic Dock config
	tint2 := strings.ReplaceAll(string(mustTemplate("tint2rc")), "@HOME@", ru.home)
	_ = writeFileOwned(filepath.Join(ru.home, ".config/tint2/tint2rc"), []byte(tint2), 0644, uid, gid)

	// Ensure ~/.config ownership
	chownRecursive(filepath.Join(ru.home, ".config"), uid, gid)
}

// configureXorg generates a headless NVIDIA Xorg config when the NVIDIA Xorg
// driver and a sm_75+ GPU are available (or XORG_DRIVER=nvidia is forced).
// On older GPUs (< 7.5, e.g. Pascal GTX 1060), NvFBC CUDA color conversion
// requires sm_75+ while UseDisplayDevice "none" has no RandR outputs for x11
// capture, so it automatically falls back to /etc/X11/xorg.conf (dummy driver
// + NVIDIA PRIME offload).
func configureXorg() (string, bool) {
	driverEnv := strings.ToLower(strings.TrimSpace(os.Getenv("XORG_DRIVER")))
	if driverEnv == "dummy" {
		log.Printf("[xorg] XORG_DRIVER=dummy set, using dummy driver")
		return "/etc/X11/xorg.conf", false
	}

	if _, err := os.Stat("/usr/lib/xorg/modules/drivers/nvidia_drv.so"); err != nil {
		log.Printf("[xorg] nvidia_drv.so not found, falling back to dummy driver")
		return "/etc/X11/xorg.conf", false
	}

	out, err := exec.Command("nvidia-smi", "--query-gpu=pci.bus_id,compute_cap", "--format=csv,noheader").Output()
	if err != nil {
		log.Printf("[xorg] nvidia-smi unavailable (%v), falling back to dummy driver", err)
		return "/etc/X11/xorg.conf", false
	}

	firstLine := strings.TrimSpace(strings.Split(strings.TrimSpace(string(out)), "\n")[0])
	fields := strings.Split(firstLine, ",")
	bdf := strings.TrimSpace(fields[0])
	if driverEnv != "nvidia" && len(fields) >= 2 {
		capStr := strings.TrimSpace(fields[1])
		var major, minor int
		if _, err := fmt.Sscanf(capStr, "%d.%d", &major, &minor); err == nil {
			if major < 7 || (major == 7 && minor < 5) {
				log.Printf("[xorg] GPU compute capability %s < 7.5 (NvFBC requires sm_75+); using dummy driver + NVIDIA offload", capStr)
				return "/etc/X11/xorg.conf", false
			}
		}
	}
	// Expected format: 00000000:01:00.0 (domain:bus:slot.func)
	parts := strings.Split(bdf, ":")
	if len(parts) != 3 {
		log.Printf("[xorg] unexpected PCI BusID %q, falling back to dummy driver", bdf)
		return "/etc/X11/xorg.conf", false
	}
	slotFunc := strings.Split(parts[2], ".")
	if len(slotFunc) != 2 {
		log.Printf("[xorg] unexpected PCI slot.func %q, falling back to dummy driver", parts[2])
		return "/etc/X11/xorg.conf", false
	}
	bus, err1 := strconv.ParseUint(parts[1], 16, 32)
	slot, err2 := strconv.ParseUint(slotFunc[0], 16, 32)
	fn, err3 := strconv.ParseUint(slotFunc[1], 16, 32)
	if err1 != nil || err2 != nil || err3 != nil {
		log.Printf("[xorg] failed to parse PCI BusID %q, falling back to dummy driver", bdf)
		return "/etc/X11/xorg.conf", false
	}

	busID := fmt.Sprintf("PCI:%d:%d:%d", bus, slot, fn)
	conf := fmt.Sprintf(`Section "ServerLayout"
    Identifier "HeadlessLayout"
    Screen 0 "Screen0"
EndSection

Section "Device"
    Identifier "Device0"
    Driver "nvidia"
    BusID "%s"
    Option "AllowEmptyInitialConfiguration" "True"
    Option "UseDisplayDevice" "none"
EndSection

Section "Screen"
    Identifier "Screen0"
    Device "Device0"
    DefaultDepth 24
    SubSection "Display"
        Depth 24
        Virtual 1920 1080
    EndSubSection
EndSection
`, busID)

	confPath := "/etc/X11/xorg.conf.nvidia"
	if err := os.WriteFile(confPath, []byte(conf), 0644); err != nil {
		log.Printf("[xorg] failed to write %s (%v), falling back to dummy driver", confPath, err)
		return "/etc/X11/xorg.conf", false
	}

	log.Printf("[xorg] configured headless NVIDIA Xorg on %s (%s)", bdf, busID)
	return confPath, true
}
