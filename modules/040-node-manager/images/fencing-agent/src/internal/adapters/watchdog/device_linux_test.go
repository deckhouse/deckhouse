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
	"errors"
	"syscall"
	"testing"

	"github.com/deckhouse/deckhouse/pkg/log"

	"fencing-agent/internal/domain"
)

// The device path is a directory: its device number is 0:0, and an open for
// writing fails with EISDIR. So EISDIR tells that Open tried to open the
// device, and another error tells that Open refused it before the open.
func TestOpenOpensOnlySoftdog(t *testing.T) {
	for _, tt := range []struct {
		name string
		// identity0 is the identity of the watchdog with the number 0:0, the
		// number of the device path.
		identity0, identity1 string
		opened               bool
	}{
		{name: "the device is the hardware watchdog", identity0: "iTCO_wdt", identity1: domain.SoftdogIdentity},
		{name: "the device is softdog", identity0: domain.SoftdogIdentity, identity1: "iTCO_wdt", opened: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			fakeWatchdog(t, root, "watchdog0", "0:0", tt.identity0)
			fakeWatchdog(t, root, "watchdog1", "251:1", tt.identity1)

			device, err := openIn(root, t.TempDir(), log.NewNop())
			if device != nil {
				t.Fatal("Open returned a device")
			}

			if opened := errors.Is(err, syscall.EISDIR); opened != tt.opened {
				t.Fatalf("Open = %v, opened %t, want opened %t", err, opened, tt.opened)
			}

			if !tt.opened && !errors.Is(err, domain.ErrWatchdogStale) {
				t.Fatalf("Open = %v, want ErrWatchdogStale", err)
			}
		})
	}
}
