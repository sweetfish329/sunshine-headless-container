package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func userEnv(ru *runtimeUser, mesa bool) []string {
	env := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/usr/games",
		"HOME=" + ru.home,
		"USER=" + ru.name,
		"LOGNAME=" + ru.name,
		"XDG_RUNTIME_DIR=" + ru.runtimeDir,
		"PULSE_SERVER=unix:" + ru.runtimeDir + "/pulse/native",
		"DISPLAY=:0",
		"SDL_VIDEODRIVER=" + envOrDefault("SDL_VIDEODRIVER", "x11"),
		"LANG=ja_JP.UTF-8",
		"LANGUAGE=ja_JP:ja",
		"LC_ALL=ja_JP.UTF-8",
		"GTK_IM_MODULE=fcitx",
		"QT_IM_MODULE=fcitx",
		"XMODIFIERS=@im=fcitx",
		"INPUT_METHOD=fcitx",
		// Proton / DXVK / NVIDIA shader cache optimizations (persisted under ~/.cache and ~/.nv)
		"PROTON_USE_WOW64=" + envOrDefault("PROTON_USE_WOW64", "1"),
		"PROTON_ENABLE_NVAPI=" + envOrDefault("PROTON_ENABLE_NVAPI", "1"),
		"DXVK_STATE_CACHE=" + envOrDefault("DXVK_STATE_CACHE", "1"),
		"DXVK_STATE_CACHE_PATH=" + envOrDefault("DXVK_STATE_CACHE_PATH", ru.home+"/.cache/dxvk"),
		"__GL_SHADER_DISK_CACHE=1",
		"__GL_SHADER_DISK_CACHE_SKIP_CLEANUP=1",
		"__GL_SHADER_DISK_CACHE_SIZE=" + envOrDefault("__GL_SHADER_DISK_CACHE_SIZE", "1073741824"),
	}
	if tz := os.Getenv("TZ"); tz != "" {
		env = append(env, "TZ="+tz)
	}
	if mesa {
		env = append(env,
			"__GLX_VENDOR_LIBRARY_NAME=mesa",
			"__EGL_VENDOR_LIBRARY_FILENAMES=/usr/share/glvnd/egl_vendor.d/50_mesa.json",
		)
	} else if _, err := os.Stat("/etc/vulkan/icd.d/nvidia_icd.json"); err == nil {
		// Pin Vulkan ICD to NVIDIA so games never fall back to CPU Lavapipe (lvp_icd.json)
		icd := envOrDefault("VK_DRIVER_FILES", "/etc/vulkan/icd.d/nvidia_icd.json")
		env = append(env,
			"VK_DRIVER_FILES="+icd,
			"VK_ICD_FILENAMES="+icd,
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

func startXorg(confPath string, nvidiaDirect bool) (*exec.Cmd, chan error, error) {
	args := []string{
		"-noreset",
		"-nolisten", "tcp",
		"+extension", "GLX",
		"+extension", "RANDR",
		"+extension", "RENDER",
		"-logfile", "/tmp/xorg.log",
		"-config", confPath,
		":0",
	}
	cmd := exec.Command("Xorg", args...)
	cmd.Env = append(os.Environ(), "DISPLAY=:0")
	if !nvidiaDirect {
		cmd.Env = append(cmd.Env,
			"__GLX_VENDOR_LIBRARY_NAME=mesa",
			"__EGL_VENDOR_LIBRARY_FILENAMES=/usr/share/glvnd/egl_vendor.d/50_mesa.json",
		)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return cmd, done, nil
}

func waitForX11(done <-chan error, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			return fmt.Errorf("Xorg exited early: %v", err)
		default:
		}
		if _, err := os.Stat("/tmp/.X11-unix/X0"); err == nil {
			check := exec.Command("xrandr")
			check.Env = append(os.Environ(), "DISPLAY=:0")
			if check.Run() == nil {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for X11")
}

func startPipeWire(ru *runtimeUser, track func(*exec.Cmd)) {
	pwCmd := userCmd(ru, false, "pipewire")
	if err := pwCmd.Start(); err != nil {
		log.Printf("[audio] warning: start pipewire: %v", err)
		return
	}
	track(pwCmd)
	go func() { _ = pwCmd.Wait() }()

	time.Sleep(200 * time.Millisecond)

	pwPulseCmd := userCmd(ru, false, "pipewire-pulse")
	if err := pwPulseCmd.Start(); err != nil {
		log.Printf("[audio] warning: start pipewire-pulse: %v", err)
	} else {
		track(pwPulseCmd)
		go func() { _ = pwPulseCmd.Wait() }()
	}

	wpCmd := userCmd(ru, false, "wireplumber")
	if err := wpCmd.Start(); err != nil {
		log.Printf("[audio] warning: start wireplumber: %v", err)
	} else {
		track(wpCmd)
		go func() { _ = wpCmd.Wait() }()
	}

	// Wait for PulseAudio compatibility server on PipeWire
	ready := false
	for i := 0; i < 50; i++ {
		check := userCmd(ru, false, "pactl", "info")
		check.Stdout = nil
		check.Stderr = nil
		if check.Run() == nil {
			ready = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		log.Printf("[audio] warning: pipewire-pulse did not become ready in time")
		return
	}

	// Ensure persistent headless null sink exists and is default
	sinksCmd := userCmd(ru, false, "pactl", "list", "short", "sinks")
	sinksCmd.Stdout = nil
	sinksOut, _ := sinksCmd.Output()
	if !strings.Contains(string(sinksOut), "\theadless\t") {
		load := userCmd(ru, false, "pactl", "load-module", "module-null-sink",
			"sink_name=headless", "sink_properties=device.description=Headless")
		load.Stdout = nil
		if err := load.Run(); err != nil {
			log.Printf("[audio] warning: load headless null-sink: %v", err)
		}
	}
	setDef := userCmd(ru, false, "pactl", "set-default-sink", "headless")
	setDef.Stdout = nil
	_ = setDef.Run()
	log.Printf("[audio] PipeWire ready with default sink 'headless'")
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

	// 2. Start Xorg (prefer direct NVIDIA driver, fallback to dummy if unavailable or fails)
	xorgConf, nvidiaDirect := configureXorg()
	xorgCmd, xorgDone, err := startXorg(xorgConf, nvidiaDirect)
	if err != nil {
		log.Fatalf("[entrypoint] start Xorg: %v", err)
	}
	if err := waitForX11(xorgDone, 10*time.Second); err != nil {
		if nvidiaDirect {
			log.Printf("[entrypoint] NVIDIA direct Xorg failed (%v), falling back to dummy driver", err)
			if xorgCmd.Process != nil {
				_ = syscall.Kill(-xorgCmd.Process.Pid, syscall.SIGTERM)
			}
			_ = os.Remove("/tmp/.X0-lock")
			_ = os.Remove("/tmp/.X11-unix/X0")
			nvidiaDirect = false
			xorgCmd, xorgDone, err = startXorg("/etc/X11/xorg.conf", false)
			if err != nil {
				log.Fatalf("[entrypoint] start fallback Xorg: %v", err)
			}
			if err := waitForX11(xorgDone, 5*time.Second); err != nil {
				log.Printf("[entrypoint] warning: %v", err)
			}
		} else {
			log.Printf("[entrypoint] warning: %v", err)
		}
	}
	track(xorgCmd)

	xhost := exec.Command("xhost", "+local:")
	xhost.Env = append(os.Environ(), "DISPLAY=:0")
	_ = xhost.Run()

	// 3. Start PipeWire audio BEFORE Sunshine so Sunshine sees the headless sink immediately
	startPipeWire(ru, track)

	// 4. Start Sunshine
	origins := os.Getenv("CSRF_ALLOWED_ORIGINS")
	if origins == "" {
		origins = "https://localhost:47990"
	}
	sunshineArgs := []string{
		"system_tray=disabled",
		"csrf_allowed_origins=" + origins,
	}
	if capEnv := strings.TrimSpace(os.Getenv("SUNSHINE_CAPTURE")); capEnv != "" {
		sunshineArgs = append(sunshineArgs, "capture="+capEnv)
	}
	sunshineArgs = append(sunshineArgs, os.Args[1:]...)
	sunshineCmd := userCmd(ru, false, "sunshine", sunshineArgs...)
	if err := sunshineCmd.Start(); err != nil {
		log.Fatalf("[entrypoint] start sunshine: %v", err)
	}
	track(sunshineCmd)

	// 5. Start desktop services (fcitx5, xfwm4)
	useMesa := !nvidiaDirect
	fcitxCmd := userCmd(ru, useMesa, "fcitx5", "-d")
	if err := fcitxCmd.Start(); err == nil {
		go func() { _ = fcitxCmd.Wait() }()
	}

	wmCmd := userCmd(ru, useMesa, "xfwm4", "--compositor=off")
	if err := wmCmd.Start(); err != nil {
		log.Printf("[entrypoint] warning: start xfwm4: %v", err)
	} else {
		track(wmCmd)
		go func() { _ = wmCmd.Wait() }()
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
		if !nvidiaDirect {
			steamCmd.Env = append(steamCmd.Env,
				"__NV_PRIME_RENDER_OFFLOAD=1",
				"__GLX_VENDOR_LIBRARY_NAME=nvidia",
				"__VK_LAYER_NV_optimus=NVIDIA_only",
			)
		}
		if err := steamCmd.Start(); err != nil {
			log.Printf("[entrypoint] warning: preload steam: %v", err)
		} else {
			mode := "NVIDIA direct"
			if !nvidiaDirect {
				mode = "NVIDIA offload"
			}
			log.Printf("[entrypoint] preloading Steam silently in background with %s (pid=%d)", mode, steamCmd.Process.Pid)
			track(steamCmd)
			go func() { _ = steamCmd.Wait() }()
		}
	}

	// 6. Supervise critical processes (Sunshine & Xorg) and handle shutdown signals
	type exitEvent struct {
		name string
		err  error
	}
	exitCh := make(chan exitEvent, 2)
	go func() { exitCh <- exitEvent{"sunshine", sunshineCmd.Wait()} }()
	go func() { exitCh <- exitEvent{"Xorg", <-xorgDone} }()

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
