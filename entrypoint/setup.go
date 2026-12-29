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
	name   string
	uid    uint32
	gid    uint32
	groups []uint32
	home   string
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
		name:   u.Username,
		uid:    uid,
		gid:    gid,
		groups: groups,
		home:   home,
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

	// Ensure /run/pulse permissions
	_ = os.MkdirAll("/run/pulse", 0755)
	chownRecursive("/run/pulse", uid, gid)

	// Install helper utilities
	_ = os.WriteFile("/usr/local/bin/desktop-start", mustTemplate("desktop-start"), 0755)
	_ = os.WriteFile("/usr/local/bin/desktop-stop", mustTemplate("desktop-stop"), 0755)
	_ = os.WriteFile("/usr/local/bin/sunshine-resize", mustTemplate("sunshine-resize"), 0755)

	// GTK2 / GTK3 themes & Japanese font
	_ = writeFileOwned(filepath.Join(ru.home, ".config/gtk-3.0/settings.ini"), mustTemplate("gtk3-settings.ini"), 0644, uid, gid)
	_ = writeFileOwned(filepath.Join(ru.home, ".gtkrc-2.0"), mustTemplate("gtkrc-2.0"), 0644, uid, gid)

	// Fcitx5 Mozc profile
	_ = writeFileOwned(filepath.Join(ru.home, ".config/fcitx5/profile"), mustTemplate("fcitx5-profile"), 0644, uid, gid)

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

	// Wingo data symlink
	wingoData := filepath.Join(ru.home, "data")
	if _, err := os.Lstat(wingoData); os.IsNotExist(err) {
		_ = os.Symlink("/usr/share/wingo", wingoData)
		_ = os.Lchown(wingoData, uid, gid)
	}

	// Ensure ~/.config ownership
	chownRecursive(filepath.Join(ru.home, ".config"), uid, gid)
}
