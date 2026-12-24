//go:build !linux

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

package verity

import "context"

// removeIncompleteMapper is a no-op on non-Linux platforms: go-dmverity builds the device mapper ioctls only for Linux.
func removeIncompleteMapper(string) (bool, error) {
	return false, nil
}

// closeUnusedMapper is a no-op outside Linux.
func closeUnusedMapper(context.Context, string, string) error { return nil }
