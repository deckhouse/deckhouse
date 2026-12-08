//go:build linux

/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package engineprep prepares the two runtime directories mounted into the
// Engine agent. It never opens a watchdog, configures the kernel or calls the API.
package engineprep

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"fencing-agent/internal/adapters/watchdog"
)

const (
	socketDirectory = "/var/run/fencing-agent"
	deviceDirectory = "/dev/fencing"
	agentUID        = 64535
)

// Prepare runs before the agent, including for Disabled Engine groups that
// participate in failure detection. Only armed groups get a watchdog alias.
func Prepare(armed bool) error {
	fd, err := directory(socketDirectory, agentUID, 0o700)
	if err != nil {
		return err
	}
	_ = unix.Close(fd)
	if !armed {
		return nil
	}

	fd, err = directory(deviceDirectory, 0, 0o755)
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	devices, err := watchdog.Devices()
	if err != nil {
		return err
	}
	for _, device := range devices {
		if !device.Softdog() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/sys/class/watchdog", device.Name, "dev"))
		if err != nil {
			return fmt.Errorf("read softdog device number: %w", err)
		}
		major, minor, err := deviceNumber(string(raw))
		if err != nil {
			return err
		}
		return publish(fd, major, minor)
	}

	// An older UKI may have no softdog. Let the agent start and report
	// WatchdogDeviceMissing instead of preventing failure detection with an
	// init-container loop. An alias left by a previous boot is not trusted.
	if err := unix.Unlinkat(fd, "watchdog", 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove stale watchdog alias: %w", err)
	}
	fmt.Fprintln(os.Stderr, "Engine has no softdog; the agent will report WatchdogDeviceMissing")
	return nil
}

// directory pins the mounted directory before changing ownership. O_NOFOLLOW
// refuses a symlink, and the descriptor keeps subsequent operations on this
// inode. DAC_OVERRIDE permits opening a directory already owned by uid 64535;
// CHOWN and FOWNER permit the ownership and mode changes below.
func directory(path string, uid int, mode uint32) (int, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open runtime directory %s: %w", path, err)
	}
	if err := unix.Fchown(fd, uid, 0); err != nil {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("chown runtime directory %s: %w", path, err)
	}
	if err := unix.Fchmod(fd, mode); err != nil {
		_ = unix.Close(fd)
		return -1, fmt.Errorf("chmod runtime directory %s: %w", path, err)
	}
	return fd, nil
}

func deviceNumber(raw string) (uint32, uint32, error) {
	major, minor, ok := strings.Cut(strings.TrimSpace(raw), ":")
	if !ok {
		return 0, 0, fmt.Errorf("invalid softdog device number %q", raw)
	}
	ma, err := strconv.ParseUint(major, 10, 32)
	if err != nil || ma == 0 {
		return 0, 0, fmt.Errorf("invalid softdog major number %q", major)
	}
	mi, err := strconv.ParseUint(minor, 10, 32)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid softdog minor number %q", minor)
	}
	return uint32(ma), uint32(mi), nil
}

func publish(fd int, major, minor uint32) error {
	const temporary = ".watchdog.new"
	if err := unix.Unlinkat(fd, temporary, 0); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove temporary watchdog alias: %w", err)
	}
	// mknod does not open or arm the device. Only the newly made alias is
	// chowned: the original /dev/watchdogN and hardware watchdogs stay intact.
	if err := unix.Mknodat(fd, temporary, unix.S_IFCHR|0o600, int(unix.Mkdev(major, minor))); err != nil {
		return fmt.Errorf("make softdog alias: %w", err)
	}
	defer func() {
		// Rename removes this name on success; cleanup is best effort on error.
		_ = unix.Unlinkat(fd, temporary, 0)
	}()
	if err := unix.Fchownat(fd, temporary, agentUID, 0, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("chown softdog alias: %w", err)
	}
	if err := unix.Fchmodat(fd, temporary, 0o660, 0); err != nil {
		return fmt.Errorf("chmod softdog alias: %w", err)
	}
	if err := unix.Renameat(fd, temporary, fd, "watchdog"); err != nil {
		return fmt.Errorf("publish softdog alias: %w", err)
	}
	return nil
}
