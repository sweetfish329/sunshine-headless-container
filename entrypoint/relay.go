package main

import (
	"context"
	"encoding/binary"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Linux uinput & evdev ioctl constants (amd64 / arm64)
const (
	uiDevCreate  = 0x00005501
	uiDevDestroy = 0x00005502
	uiDevSetup   = 0x405c5503 // _IOW('U', 3, struct uinput_setup [92 bytes])
	uiAbsSetup   = 0x401c5504 // _IOW('U', 4, struct uinput_abs_setup [28 bytes])
	uiSetEvBit   = 0x40045564
	uiSetKeyBit  = 0x40045565
	uiSetRelBit  = 0x40045566
	uiSetAbsBit  = 0x40045567
	uiSetPropBit = 0x4004556e

	eviocgabsBase = 0x80184540 // _IOR('E', 0x40 + abs, struct input_absinfo [24 bytes])

	evSyn = 0x00
	evKey = 0x01
	evRel = 0x02
	evAbs = 0x03

	synReport = 0x00

	relX           = 0x00
	relY           = 0x01
	relHWheel      = 0x06
	relWheel       = 0x08
	relWheelHiRes  = 0x0b
	relHWheelHiRes = 0x0c

	absX = 0x00
	absY = 0x01

	btnLeft    = 0x110
	btnRight   = 0x111
	btnMiddle  = 0x112
	btnSide    = 0x113
	btnExtra   = 0x114
	btnForward = 0x115
	btnBack    = 0x116
	btnTouch   = 0x14a

	inputPropPointer = 0x00
	inputPropDirect  = 0x01
	busVirtual       = 0x06
	absTargetMax     = 65535
)

var mouseButtons = []uintptr{btnLeft, btnRight, btnMiddle, btnSide, btnExtra, btnForward, btnBack}

type inputID struct {
	BusType, Vendor, Product, Version uint16
}

type uinputSetup struct {
	ID           inputID
	Name         [80]byte
	FFEffectsMax uint32
}

type inputAbsInfo struct {
	Value, Minimum, Maximum, Fuzz, Flat, Resolution int32
}

type uinputAbsSetup struct {
	Code    uint16
	_       uint16
	AbsInfo inputAbsInfo
}

type inputEvent struct {
	Sec   int64
	Usec  int64
	Type  uint16
	Code  uint16
	Value int32
}

type relayDevice struct {
	name string
	file *os.File
	mu   sync.Mutex
}

func ioctl(fd, req, arg uintptr) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg); errno != 0 {
		return errno
	}
	return nil
}

func setBits(fd, req uintptr, bits ...uintptr) error {
	for _, b := range bits {
		if err := ioctl(fd, req, b); err != nil {
			return err
		}
	}
	return nil
}

func (d *relayDevice) writeEvent(ev *inputEvent) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return binary.Write(d.file, binary.LittleEndian, ev)
}

func (d *relayDevice) close() {
	if d.file != nil {
		_ = ioctl(d.file.Fd(), uiDevDestroy, 0)
		_ = d.file.Close()
	}
}

func createUInputDevice(name string, productID uint16, configure func(fd uintptr) error) (*relayDevice, error) {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fd := f.Fd()
	if err := configure(fd); err != nil {
		f.Close()
		return nil, err
	}
	var setup uinputSetup
	setup.ID = inputID{BusType: busVirtual, Vendor: 0x1234, Product: productID, Version: 1}
	copy(setup.Name[:], name)
	if err := ioctl(fd, uiDevSetup, uintptr(unsafe.Pointer(&setup))); err != nil {
		f.Close()
		return nil, err
	}
	if err := ioctl(fd, uiDevCreate, 0); err != nil {
		f.Close()
		return nil, err
	}
	return &relayDevice{name: name, file: f}, nil
}

func getAbsInfo(fd uintptr, code uint16) (inputAbsInfo, bool) {
	var info inputAbsInfo
	if err := ioctl(fd, uintptr(eviocgabsBase+uint32(code)), uintptr(unsafe.Pointer(&info))); err != nil {
		return info, false
	}
	return info, info.Maximum > info.Minimum
}

func rescaleAbs(val int32, info inputAbsInfo) int32 {
	if info.Maximum <= info.Minimum || (info.Minimum == 0 && info.Maximum == absTargetMax) {
		return val
	}
	scaled := int64(val-info.Minimum) * absTargetMax / int64(info.Maximum-info.Minimum)
	return int32(min(max(scaled, 0), absTargetMax))
}

func relayLoop(ctx context.Context, devPath, devName string, target *relayDevice, isAbs, isTouch bool, onDone func()) {
	defer onDone()
	f, err := os.Open(devPath)
	if err != nil {
		log.Printf("[input-relay] open %s (%s) failed: %v", devPath, devName, err)
		return
	}
	defer f.Close()

	go func() {
		<-ctx.Done()
		_ = f.Close()
	}()

	var absXInfo, absYInfo inputAbsInfo
	var hasAbsX, hasAbsY bool
	if isAbs {
		absXInfo, hasAbsX = getAbsInfo(f.Fd(), absX)
		absYInfo, hasAbsY = getAbsInfo(f.Fd(), absY)
		log.Printf("[input-relay] attached %s (%s) -> %s (absX=%d..%d, absY=%d..%d)",
			devPath, devName, target.name, absXInfo.Minimum, absXInfo.Maximum, absYInfo.Minimum, absYInfo.Maximum)
	} else {
		log.Printf("[input-relay] attached %s (%s) -> %s", devPath, devName, target.name)
	}

	var ev inputEvent
	for {
		if err := binary.Read(f, binary.LittleEndian, &ev); err != nil {
			if ctx.Err() == nil {
				log.Printf("[input-relay] detached %s (%s): %v", devPath, devName, err)
			}
			return
		}
		if isAbs && ev.Type == evAbs {
			switch ev.Code {
			case absX:
				if hasAbsX {
					ev.Value = rescaleAbs(ev.Value, absXInfo)
				}
			case absY:
				if hasAbsY {
					ev.Value = rescaleAbs(ev.Value, absYInfo)
				}
			default:
				continue
			}
		}
		if isTouch && ev.Type == evKey && ev.Code == btnTouch {
			ev.Code = btnLeft
		}
		if ev.Type != evSyn && ev.Type != evKey && ev.Type != evRel && ev.Type != evAbs {
			continue
		}
		if ev.Type == evSyn && ev.Code != synReport {
			continue
		}
		if err := target.writeEvent(&ev); err != nil && ctx.Err() == nil {
			log.Printf("[input-relay] write to %s failed: %v", target.name, err)
		}
	}
}

// startInputRelay creates persistent uinput devices before Xorg starts and relays
// dynamic Sunshine/libvirtualhid input devices into them until ctx is cancelled.
func startInputRelay(ctx context.Context) (ready <-chan struct{}, done <-chan struct{}) {
	readyCh := make(chan struct{})
	doneCh := make(chan struct{})

	go func() {
		defer close(doneCh)

		kbd, err := createUInputDevice("sunshine-relay-keyboard", 0x0001, func(fd uintptr) error {
			if err := setBits(fd, uiSetEvBit, evKey); err != nil {
				return err
			}
			for k := uintptr(1); k <= 248; k++ {
				if err := ioctl(fd, uiSetKeyBit, k); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			log.Printf("[input-relay] warning: /dev/uinput unavailable (%v); skipping relay", err)
			close(readyCh)
			return
		}
		defer kbd.close()

		relMouse, err := createUInputDevice("sunshine-relay-mouse", 0x0002, func(fd uintptr) error {
			if err := setBits(fd, uiSetEvBit, evKey, evRel); err != nil {
				return err
			}
			if err := setBits(fd, uiSetKeyBit, mouseButtons...); err != nil {
				return err
			}
			if err := setBits(fd, uiSetRelBit, relX, relY, relWheel, relHWheel, relWheelHiRes, relHWheelHiRes); err != nil {
				return err
			}
			_ = ioctl(fd, uiSetPropBit, inputPropPointer)
			return nil
		})
		if err != nil {
			log.Printf("[input-relay] warning: create rel mouse failed: %v", err)
			close(readyCh)
			return
		}
		defer relMouse.close()

		absMouse, err := createUInputDevice("sunshine-relay-mouse-abs", 0x0003, func(fd uintptr) error {
			if err := setBits(fd, uiSetEvBit, evKey, evAbs); err != nil {
				return err
			}
			if err := setBits(fd, uiSetKeyBit, mouseButtons...); err != nil {
				return err
			}
			for _, axis := range []uint16{absX, absY} {
				if err := ioctl(fd, uiSetAbsBit, uintptr(axis)); err != nil {
					return err
				}
				absSetup := uinputAbsSetup{Code: axis, AbsInfo: inputAbsInfo{Minimum: 0, Maximum: absTargetMax}}
				if err := ioctl(fd, uiAbsSetup, uintptr(unsafe.Pointer(&absSetup))); err != nil {
					return err
				}
			}
			_ = ioctl(fd, uiSetPropBit, inputPropDirect)
			return nil
		})
		if err != nil {
			log.Printf("[input-relay] warning: create abs mouse failed: %v", err)
			close(readyCh)
			return
		}
		defer absMouse.close()

		log.Printf("[input-relay] created persistent uinput devices: %s, %s, %s", kbd.name, relMouse.name, absMouse.name)

		// Allow host udevd to tag the new uinput devices in /run/udev/data/ before Xorg enumerates them
		select {
		case <-time.After(1 * time.Second):
		case <-ctx.Done():
			close(readyCh)
			return
		}
		close(readyCh)

		var activeMu sync.Mutex
		active := make(map[string]bool)

		scan := func() {
			entries, _ := filepath.Glob("/sys/class/input/event*/device/name")
			for _, namePath := range entries {
				raw, err := os.ReadFile(namePath)
				if err != nil {
					continue
				}
				devName := strings.TrimSpace(string(raw))
				lower := strings.ToLower(devName)
				if strings.HasPrefix(lower, "sunshine-relay-") {
					continue
				}
				if !strings.Contains(lower, "libvirtualhid") && !strings.Contains(lower, "passthrough") && !strings.Contains(lower, "sunshine") {
					continue
				}
				parts := strings.Split(namePath, "/")
				if len(parts) < 5 {
					continue
				}
				devPath := filepath.Join("/dev/input", parts[4])

				var target *relayDevice
				var isAbs, isTouch bool
				switch {
				case strings.Contains(lower, "keyboard"):
					target = kbd
				case strings.Contains(lower, "mouse") && strings.Contains(lower, "absolute"):
					target, isAbs = absMouse, true
				case strings.Contains(lower, "mouse"):
					target = relMouse
				case strings.Contains(lower, "touchscreen"):
					target, isAbs, isTouch = absMouse, true, true
				default:
					continue
				}

				activeMu.Lock()
				if active[devPath] {
					activeMu.Unlock()
					continue
				}
				active[devPath] = true
				activeMu.Unlock()

				go relayLoop(ctx, devPath, devName, target, isAbs, isTouch, func() {
					activeMu.Lock()
					delete(active, devPath)
					activeMu.Unlock()
				})
			}
		}

		ticker := time.NewTicker(300 * time.Millisecond)
		defer ticker.Stop()

		scan()
		for {
			select {
			case <-ticker.C:
				scan()
			case <-ctx.Done():
				log.Printf("[input-relay] shutting down")
				return
			}
		}
	}()

	return readyCh, doneCh
}
