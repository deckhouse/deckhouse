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

package engineprep

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeviceNumber(t *testing.T) {
	for _, tt := range []struct {
		raw          string
		major, minor uint32
		valid        bool
	}{
		{"243:1\n", 243, 1, true}, {"251:0", 251, 0, true},
		{"", 0, 0, false}, {"243", 0, 0, false}, {"0:1", 0, 0, false},
		{"-1:0", 0, 0, false}, {"243:1:2", 0, 0, false},
		{"4294967296:1", 0, 0, false}, {"243:4294967296", 0, 0, false},
	} {
		t.Run(tt.raw, func(t *testing.T) {
			major, minor, err := deviceNumber(tt.raw)
			if (err == nil) != tt.valid || major != tt.major || minor != tt.minor {
				t.Fatalf("deviceNumber(%q)=(%d,%d,%v)", tt.raw, major, minor, err)
			}
		})
	}
}

func TestDirectoryRefusesSymlink(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "runtime")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if fd, err := directory(link, agentUID, 0o700); err == nil {
		t.Fatalf("symlink accepted, fd=%d", fd)
	}
	after, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || before.Mode() != after.Mode() {
		t.Fatal("symlink target changed")
	}
}
