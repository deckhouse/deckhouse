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

package main

import (
	"flag"
	"fmt"
	"os"

	"fencing-agent/internal/engineprep"
)

func main() {
	watchdog := flag.Bool("watchdog", false, "publish the softdog device for an armed Engine group")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "prepare-engine accepts only --watchdog")
		os.Exit(1)
	}
	if err := engineprep.Prepare(*watchdog); err != nil {
		fmt.Fprintln(os.Stderr, "prepare Engine fencing runtime:", err)
		os.Exit(1)
	}
}
