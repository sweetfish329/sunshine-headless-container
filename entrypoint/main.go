package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

func userEnv(ru *runtimeUser, mesa bool) []string {
	env := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/usr/games",
		"HOME=" + ru.home,
		"USER=" + ru.name,
		"LOGNAME=" + ru.name,
		"DISPLAY=:0",
		"LANG=ja_JP.UTF-8",
		"LANGUAGE=ja_JP:ja",
		"LC_ALL=ja_JP.UTF-8",
		"GTK_IM_MODULE=fcitx",
		"QT_IM_MODULE=fcitx",
		"XMODIFIERS=@im=fcitx",
		"INPUT_METHOD=fcitx",
	}
	if tz := os.Getenv("TZ"); tz != "" {
		env = append(env, "TZ="+tz)
	}
	if mesa {
		env = append(env,
			"__GLX_VENDOR_LIBRARY_NAME=mesa",
			"__EGL_VENDOR_LIBRARY_FILENAMES=/usr/share/glvnd/egl_vendor.d/50_mesa.json",
		)
	}
	return env
}

func userCmd(ru *runtimeUser, mesa bool, name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = ru.home
	cmd.Env = userEnv(ru, mesa)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
		Credential: &syscall.Credential{
			Uid:    ru.uid,
			Gid:    ru.gid,
			Groups: ru.groups,
		},
	}
	return cmd
}

func waitForX11(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat("/tmp/.X11-unix/X0"); err == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for /tmp/.X11-unix/X0")
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	ru, err := resolveUser()
	if err != nil {
		log.Fatalf("[entrypoint] resolveUser: %v", err)
	}
	log.Printf("[entrypoint] running as user %s (uid=%d, gid=%d, home=%s)", ru.name, ru.uid, ru.gid, ru.home)

	setupSystemAndUser(ru)

	// Start dbus
	_ = exec.Command("service", "dbus", "start").Run()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Start persistent input relay BEFORE Xorg so Xorg always discovers the virtual devices
	relayReady, relayDone := startInputRelay(ctx)
	<-relayReady

	var managedMu sync.Mutex
	var managed []*exec.Cmd
	track := func(c *exec.Cmd) {
		managedMu.Lock()
		managed = append(managed, c)
		managedMu.Unlock()
	}

	// 2. Start Xorg with dummy driver
	xorgCmd := exec.Command("Xorg",
		"-noreset",
		"+extension", "GLX",
		"+extension", "RANDR",
		"+extension", "RENDER",
		"-logfile", "/tmp/xorg.log",
		"-config", "/etc/X11/xorg.conf",
		":0",
	)
	xorgCmd.Env = append(os.Environ(),
		"DISPLAY=:0",
		"__GLX_VENDOR_LIBRARY_NAME=mesa",
		"__EGL_VENDOR_LIBRARY_FILENAMES=/usr/share/glvnd/egl_vendor.d/50_mesa.json",
	)
	xorgCmd.Stdout = os.Stdout
	xorgCmd.Stderr = os.Stderr
	xorgCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := xorgCmd.Start(); err != nil {
		log.Fatalf("[entrypoint] start Xorg: %v", err)
	}
	track(xorgCmd)

	if err := waitForX11(5 * time.Second); err != nil {
		log.Printf("[entrypoint] warning: %v", err)
	}
	xhost := exec.Command("xhost", "+local:")
	xhost.Env = append(os.Environ(), "DISPLAY=:0")
	_ = xhost.Run()

	// 3. Start Sunshine
	origins := os.Getenv("CSRF_ALLOWED_ORIGINS")
	if origins == "" {
		origins = "https://localhost:47990"
	}
	sunshineArgs := append([]string{
		"system_tray=disabled",
		"csrf_allowed_origins=" + origins,
	}, os.Args[1:]...)
	sunshineCmd := userCmd(ru, false, "sunshine", sunshineArgs...)
	if err := sunshineCmd.Start(); err != nil {
		log.Fatalf("[entrypoint] start sunshine: %v", err)
	}
	track(sunshineCmd)

	// 4. Start desktop services (fcitx5, PulseAudio, Wingo)
	fcitxCmd := userCmd(ru, true, "fcitx5", "-d")
	if err := fcitxCmd.Start(); err == nil {
		go func() { _ = fcitxCmd.Wait() }()
	}

	paCmd := userCmd(ru, true, "pulseaudio", "--start", "--exit-idle-time=-1", "--system=false")
	_ = paCmd.Run()

	if _, err := os.Stat(filepath.Join(ru.home, ".config/wingo")); os.IsNotExist(err) {
		_ = userCmd(ru, true, "wingo", "--write-config").Run()
	}

	wingoCmd := userCmd(ru, true, "wingo")
	if err := wingoCmd.Start(); err != nil {
		log.Printf("[entrypoint] warning: start wingo: %v", err)
	} else {
		track(wingoCmd)
		go func() { _ = wingoCmd.Wait() }()
	}

	// Optional: preload Steam silently in the background so Big Picture opens instantly
	preloadSteam := strings.ToLower(strings.TrimSpace(os.Getenv("PRELOAD_STEAM")))
	if preloadSteam != "false" && preloadSteam != "0" {
		steamArgs := []string{"-silent"}
		disableGPUCEF := strings.ToLower(strings.TrimSpace(os.Getenv("STEAM_DISABLE_GPU_CEF")))
		if disableGPUCEF == "true" || disableGPUCEF == "1" {
			steamArgs = append(steamArgs, "-cef-disable-gpu", "-cef-disable-gpu-compositing")
		}
		steamCmd := userCmd(ru, false, "/usr/games/steam", steamArgs...)
		steamCmd.Env = append(steamCmd.Env,
			"__NV_PRIME_RENDER_OFFLOAD=1",
			"__GLX_VENDOR_LIBRARY_NAME=nvidia",
			"__VK_LAYER_NV_optimus=NVIDIA_only",
		)
		if err := steamCmd.Start(); err != nil {
			log.Printf("[entrypoint] warning: preload steam: %v", err)
		} else {
			log.Printf("[entrypoint] preloading Steam silently in background with NVIDIA offload (pid=%d)", steamCmd.Process.Pid)
			track(steamCmd)
			go func() { _ = steamCmd.Wait() }()
		}
	}

	// 5. Supervise critical processes (Sunshine & Xorg) and handle shutdown signals
	type exitEvent struct {
		name string
		err  error
	}
	exitCh := make(chan exitEvent, 2)
	go func() { exitCh <- exitEvent{"sunshine", sunshineCmd.Wait()} }()
	go func() { exitCh <- exitEvent{"Xorg", xorgCmd.Wait()} }()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	exitCode := 0
	select {
	case sig := <-sigCh:
		log.Printf("[entrypoint] received %v, shutting down...", sig)
	case ev := <-exitCh:
		log.Printf("[entrypoint] critical process %s exited (%v), shutting down...", ev.name, ev.err)
		if ev.err != nil {
			exitCode = 1
		}
	}

	// Graceful shutdown of input-relay and all managed process groups
	cancel()
	managedMu.Lock()
	for _, c := range managed {
		if c.Process != nil {
			_ = syscall.Kill(-c.Process.Pid, syscall.SIGTERM)
		}
	}
	managedMu.Unlock()

	select {
	case <-relayDone:
	case <-time.After(3 * time.Second):
	}
	time.Sleep(500 * time.Millisecond)

	os.Exit(exitCode)
}
