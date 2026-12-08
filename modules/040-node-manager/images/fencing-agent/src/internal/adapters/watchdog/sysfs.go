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

package watchdog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"fencing-agent/internal/domain"
)

const (
	sysfsClassWatchdog = "/sys/class/watchdog"

	// miscMajor and legacyWatchdogMinor identify /dev/watchdog, the misc device the
	// kernel creates for the first registered watchdog only, i.e. watchdog0.
	miscMajor           = 10
	legacyWatchdogMinor = 130
)

// Info is the sysfs view of one watchdog of the node. An attribute that the
// kernel does not show is empty.
type Info struct {
	Name     string
	Identity string
	State    string
	Nowayout string
	Timeout  string
}

// Softdog tells whether the watchdog is softdog.
func (i Info) Softdog() bool {
	return i.Identity == domain.SoftdogIdentity
}

// Devices lists the watchdogs of the node. It does not open them.
func Devices() ([]Info, error) {
	return devicesIn(sysfsClassWatchdog)
}

// devicesIn lists the watchdogs in root. Without root the node has no
// watchdog driver.
func devicesIn(root string) ([]Info, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read %s: %w", root, err)
	}

	devices := make([]Info, 0, len(entries))

	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		devices = append(devices, Info{
			Name:     entry.Name(),
			Identity: attribute(dir, "identity"),
			State:    attribute(dir, "state"),
			Nowayout: attribute(dir, "nowayout"),
			Timeout:  attribute(dir, "timeout"),
		})
	}

	return devices, nil
}

// attribute returns the value of a sysfs attribute, or an empty string when
// it cannot be read.
func attribute(dir, name string) string {
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(raw))
}

// softdogDirIn maps a watchdog device number onto its entry in root and makes
// sure that the entry is softdog. The agent uses only softdog: the open starts
// the timer, and another watchdog can reset the node instead of the panic.
//
// When the device is not softdog, the error tells why:
//   - domain.ErrWatchdogStale: softdog has another device number. A restart
//     of the container gives the new device.
//   - fs.ErrNotExist: the node has no softdog, or the device is the legacy
//     alias, which always leads to watchdog0.
func softdogDirIn(root string, major, minor uint32) (string, error) {
	dir, err := sysfsDirIn(root, major, minor)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	if err == nil {
		identity := attribute(dir, "identity")
		if identity == domain.SoftdogIdentity {
			return dir, nil
		}

		err = fmt.Errorf("the watchdog %s is %q, not softdog", filepath.Base(dir), identity)
	}

	devices, listErr := devicesIn(root)
	if listErr != nil {
		return "", errors.Join(err, listErr)
	}

	legacy := major == miscMajor && minor == legacyWatchdogMinor
	if !legacy && slices.ContainsFunc(devices, Info.Softdog) {
		return "", fmt.Errorf("%w: %w", domain.ErrWatchdogStale, err)
	}

	return "", fmt.Errorf("softdog is not at the device number %d:%d: %w: %w", major, minor, err, fs.ErrNotExist)
}

// nowayoutIn reads the nowayout attribute of the softdog with this device
// number. Any failure is an error, never a false: with nowayout on the kernel
// ignores Magic Close, so an unverified setting must keep the watchdog unarmed.
func nowayoutIn(root string, major, minor uint32) (bool, error) {
	dir, err := softdogDirIn(root, major, minor)
	if err != nil {
		return false, err
	}

	path := filepath.Join(dir, "nowayout")

	raw, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}

	switch value := strings.TrimSpace(string(raw)); value {
	case "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("unexpected value %q in %s", value, path)
	}
}

// activeIn reads the state attribute of the softdog with this device number.
// The timer runs in the state "active".
func activeIn(root string, major, minor uint32) (bool, error) {
	dir, err := softdogDirIn(root, major, minor)
	if err != nil {
		return false, err
	}

	path := filepath.Join(dir, "state")

	raw, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}

	switch value := strings.TrimSpace(string(raw)); value {
	case "active":
		return true, nil
	case "inactive":
		return false, nil
	default:
		return false, fmt.Errorf("unexpected value %q in %s", value, path)
	}
}

// sysfsDirIn maps a watchdog device number onto its /sys/class/watchdog entry.
func sysfsDirIn(root string, major, minor uint32) (string, error) {
	// The legacy alias carries the misc device number, not the watchdog's own cdev
	// number, so it cannot be matched against sysfs.
	if major == miscMajor && minor == legacyWatchdogMinor {
		dir := filepath.Join(root, "watchdog0")
		if _, err := os.Stat(dir); err != nil {
			return "", fmt.Errorf("resolve the legacy watchdog device through %s: %w", dir, err)
		}

		return dir, nil
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", root, err)
	}

	want := fmt.Sprintf("%d:%d", major, minor)

	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())

		raw, err := os.ReadFile(filepath.Join(dir, "dev"))
		if err != nil {
			continue
		}

		if strings.TrimSpace(string(raw)) == want {
			return dir, nil
		}
	}

	// No watchdog driver has this device number: the device is not there.
	return "", fmt.Errorf("no entry in %s matches device number %s: %w", root, want, fs.ErrNotExist)
}
