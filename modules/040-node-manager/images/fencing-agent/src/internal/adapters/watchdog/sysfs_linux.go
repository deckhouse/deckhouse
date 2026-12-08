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

package watchdog

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Nowayout reports whether the kernel refuses to stop this softdog.
//
// There is no ioctl for it. WDIOF_MAGICCLOSE is a driver capability, while
// nowayout is a build or module setting that makes the kernel ignore Magic Close
// (watchdog_stop returns EBUSY). Reading it through sysfs avoids opening the
// device, so a refusal never leaves an armed watchdog behind. A device that is
// not softdog is an error.
func Nowayout(devicePath string) (bool, error) {
	major, minor, err := deviceNumber(devicePath)
	if err != nil {
		return false, err
	}

	return nowayoutIn(sysfsClassWatchdog, major, minor)
}

// Active reports whether the timer of this softdog runs. A process that closes
// the device without Magic Close leaves the timer active. The read does not
// open the device. A device that is not softdog is an error.
func Active(devicePath string) (bool, error) {
	major, minor, err := deviceNumber(devicePath)
	if err != nil {
		return false, err
	}

	return activeIn(sysfsClassWatchdog, major, minor)
}

// checkSoftdogIn makes sure that root shows softdog at the device number of
// devicePath. It does not open the device.
func checkSoftdogIn(root, devicePath string) error {
	major, minor, err := deviceNumber(devicePath)
	if err != nil {
		return err
	}

	_, err = softdogDirIn(root, major, minor)

	return err
}

func deviceNumber(devicePath string) (uint32, uint32, error) {
	var stat unix.Stat_t
	if err := unix.Stat(devicePath, &stat); err != nil {
		return 0, 0, fmt.Errorf("stat %q: %w", devicePath, err)
	}

	return unix.Major(stat.Rdev), unix.Minor(stat.Rdev), nil
}
