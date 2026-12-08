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
	"testing"

	"fencing-agent/internal/domain"
)

// A cdev number, as /dev/watchdog1 would have, unlike the misc number of the
// legacy /dev/watchdog alias.
const (
	testMajor = 251
	testMinor = 1
)

// fakeWatchdog creates the sysfs entry of a watchdog with this device number
// and identity.
func fakeWatchdog(t *testing.T, root, name, deviceNumber, identity string) {
	t.Helper()

	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create sysfs entry: %v", err)
	}

	for attr, value := range map[string]string{"dev": deviceNumber, "identity": identity} {
		if err := os.WriteFile(filepath.Join(dir, attr), []byte(value+"\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", attr, err)
		}
	}
}

// fakeSysfsEntry creates the sysfs entry of a softdog.
func fakeSysfsEntry(t *testing.T, root, name, deviceNumber, nowayoutValue string) {
	t.Helper()

	fakeWatchdog(t, root, name, deviceNumber, domain.SoftdogIdentity)

	if nowayoutValue == "" {
		return
	}

	if err := os.WriteFile(filepath.Join(root, name, "nowayout"), []byte(nowayoutValue+"\n"), 0o644); err != nil {
		t.Fatalf("write nowayout: %v", err)
	}
}

func TestNowayoutReadsTheEntryMatchingTheDeviceNumber(t *testing.T) {
	root := t.TempDir()

	// Only the device number identifies the entry, so the decoy must not be read.
	fakeSysfsEntry(t, root, "watchdog7", "251:1", "0")
	fakeWatchdog(t, root, "watchdog3", "251:0", "iTCO_wdt")

	if err := os.WriteFile(filepath.Join(root, "watchdog3", "nowayout"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	blocked, err := nowayoutIn(root, testMajor, testMinor)
	if err != nil {
		t.Fatalf("nowayoutIn returned an error: %v", err)
	}

	if blocked {
		t.Error("nowayout is 0 for this device, want false")
	}
}

func TestNowayoutReportsAnEnabledSetting(t *testing.T) {
	root := t.TempDir()
	fakeSysfsEntry(t, root, "watchdog1", "251:1", "1")

	blocked, err := nowayoutIn(root, testMajor, testMinor)
	if err != nil {
		t.Fatalf("nowayoutIn returned an error: %v", err)
	}

	if !blocked {
		t.Error("nowayout is 1 for this device, want true")
	}
}

// /dev/watchdog is the misc alias of the first registered watchdog, so its own
// device number never appears in sysfs and the mapping must be hardcoded.
func TestNowayoutMapsTheLegacyDeviceToWatchdogZero(t *testing.T) {
	root := t.TempDir()
	fakeSysfsEntry(t, root, "watchdog0", "251:0", "1")

	blocked, err := nowayoutIn(root, miscMajor, legacyWatchdogMinor)
	if err != nil {
		t.Fatalf("nowayoutIn returned an error: %v", err)
	}

	if !blocked {
		t.Error("the legacy device must resolve to watchdog0, which has nowayout 1")
	}
}

func TestNowayoutFailsWhenTheLegacyEntryIsMissing(t *testing.T) {
	root := t.TempDir()
	fakeSysfsEntry(t, root, "watchdog1", "251:1", "0")

	// The device node is there, but the driver is not loaded yet.
	if _, err := nowayoutIn(root, miscMajor, legacyWatchdogMinor); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a legacy device without a watchdog0 entry must be a missing device, got %v", err)
	}
}

func TestNowayoutFailsWhenNoEntryMatches(t *testing.T) {
	root := t.TempDir()
	fakeSysfsEntry(t, root, "watchdog1", "251:1", "0")

	if _, err := nowayoutIn(root, testMajor, 2); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a device number without a sysfs entry must be a missing device, got %v", err)
	}
}

// Every failure must be an error, never a false: the agent will not arm a
// watchdog whose nowayout setting it could not read.
func TestNowayoutFailsWhenItCannotBeVerified(t *testing.T) {
	t.Run("unexpected value", func(t *testing.T) {
		root := t.TempDir()
		fakeSysfsEntry(t, root, "watchdog1", "251:1", "maybe")

		if _, err := nowayoutIn(root, testMajor, testMinor); err == nil {
			t.Error("an unparsable nowayout value must be an error")
		}
	})

	t.Run("missing attribute", func(t *testing.T) {
		root := t.TempDir()
		fakeSysfsEntry(t, root, "watchdog1", "251:1", "")

		if _, err := nowayoutIn(root, testMajor, testMinor); err == nil {
			t.Error("a missing nowayout attribute must be an error")
		}
	})

	t.Run("no matching entry", func(t *testing.T) {
		root := t.TempDir()
		fakeSysfsEntry(t, root, "watchdog0", "251:0", "0")

		if _, err := nowayoutIn(root, testMajor, testMinor); err == nil {
			t.Error("a device without a sysfs entry must be an error")
		}
	})

	t.Run("missing sysfs root", func(t *testing.T) {
		if _, err := nowayoutIn(filepath.Join(t.TempDir(), "absent"), testMajor, testMinor); err == nil {
			t.Error("an unreadable sysfs root must be an error")
		}
	})
}

func TestActiveReadsTheState(t *testing.T) {
	for _, tt := range []struct {
		state  string
		active bool
		err    bool
	}{
		{state: "active", active: true},
		{state: "inactive", active: false},
		{state: "unknown", err: true},
		{state: "", err: true},
	} {
		t.Run(tt.state, func(t *testing.T) {
			root := t.TempDir()
			fakeSysfsEntry(t, root, "watchdog1", "251:1", "0")

			if tt.state != "" {
				if err := os.WriteFile(filepath.Join(root, "watchdog1", "state"), []byte(tt.state+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			active, err := activeIn(root, testMajor, testMinor)
			if (err != nil) != tt.err || active != tt.active {
				t.Fatalf("activeIn = %t, %v; want %t, error %t", active, err, tt.active, tt.err)
			}
		})
	}
}

// softdogAndHardware are the two orders of loading: softdog after a hardware
// watchdog, and softdog before it.
var softdogAndHardware = []struct {
	name              string
	softdog, hardware string
	softdogNumber     uint32
	hardwareNumber    uint32
}{
	{name: "hardware watchdog first", softdog: "watchdog1", hardware: "watchdog0", softdogNumber: 1, hardwareNumber: 0},
	{name: "softdog first", softdog: "watchdog0", hardware: "watchdog1", softdogNumber: 0, hardwareNumber: 1},
}

func fakeSoftdogAndHardware(t *testing.T, softdog, hardware string, softdogNumber, hardwareNumber uint32) string {
	t.Helper()

	root := t.TempDir()
	fakeWatchdog(t, root, hardware, fmt.Sprintf("251:%d", hardwareNumber), "iTCO_wdt")
	fakeSysfsEntry(t, root, softdog, fmt.Sprintf("251:%d", softdogNumber), "0")

	return root
}

// The agent finds softdog by its identity, not by its number, and refuses the
// hardware watchdog.
func TestOnlySoftdogIsAccepted(t *testing.T) {
	for _, tt := range softdogAndHardware {
		t.Run(tt.name, func(t *testing.T) {
			root := fakeSoftdogAndHardware(t, tt.softdog, tt.hardware, tt.softdogNumber, tt.hardwareNumber)

			dir, err := softdogDirIn(root, testMajor, tt.softdogNumber)
			if err != nil || filepath.Base(dir) != tt.softdog {
				t.Fatalf("softdogDirIn(softdog) = %q, %v; want %s", dir, err, tt.softdog)
			}

			// A device in the pod with the number of the hardware watchdog is a
			// stale device: softdog is loaded with another number.
			if _, err := softdogDirIn(root, testMajor, tt.hardwareNumber); !errors.Is(err, domain.ErrWatchdogStale) {
				t.Errorf("softdogDirIn(hardware) = %v, want ErrWatchdogStale", err)
			}

			if _, err := activeIn(root, testMajor, tt.hardwareNumber); err == nil {
				t.Error("activeIn read the state of the hardware watchdog")
			}

			if _, err := nowayoutIn(root, testMajor, tt.hardwareNumber); err == nil {
				t.Error("nowayoutIn read nowayout of the hardware watchdog")
			}
		})
	}
}

// /dev/watchdog always leads to watchdog0, so a restart of the agent does not
// change it: a hardware watchdog0 is a missing softdog, not a stale device.
func TestLegacyDeviceOfAHardwareWatchdogIsAMissingSoftdog(t *testing.T) {
	root := fakeSoftdogAndHardware(t, "watchdog1", "watchdog0", 1, 0)

	_, err := softdogDirIn(root, miscMajor, legacyWatchdogMinor)
	if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, domain.ErrWatchdogStale) {
		t.Fatalf("softdogDirIn(/dev/watchdog) = %v, want a missing device", err)
	}
}

// Without softdog a restart of the agent does not help: the device is missing.
func TestHardwareWatchdogWithoutSoftdogIsAMissingSoftdog(t *testing.T) {
	root := t.TempDir()
	fakeWatchdog(t, root, "watchdog0", "251:0", "iTCO_wdt")

	_, err := softdogDirIn(root, testMajor, 0)
	if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, domain.ErrWatchdogStale) {
		t.Fatalf("softdogDirIn = %v, want a missing device", err)
	}
}

func TestDevicesListsEveryWatchdog(t *testing.T) {
	root := fakeSoftdogAndHardware(t, "watchdog1", "watchdog0", 1, 0)

	devices, err := devicesIn(root)
	if err != nil {
		t.Fatal(err)
	}

	want := []Info{
		{Name: "watchdog0", Identity: "iTCO_wdt"},
		{Name: "watchdog1", Identity: domain.SoftdogIdentity, Nowayout: "0"},
	}
	if !slices.Equal(devices, want) {
		t.Fatalf("devicesIn = %+v, want %+v", devices, want)
	}

	if devices[0].Softdog() || !devices[1].Softdog() {
		t.Fatalf("Softdog() is wrong: %+v", devices)
	}

	none, err := devicesIn(filepath.Join(root, "absent"))
	if err != nil || len(none) != 0 {
		t.Fatalf("devicesIn without the class directory = %v, %v; want no device", none, err)
	}
}
