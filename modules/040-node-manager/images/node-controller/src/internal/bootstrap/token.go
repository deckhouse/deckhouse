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

package bootstrap

import "strings"

func RenewBootstrapToken(payload []byte, token string) ([]byte, bool) {
	lines := strings.SplitAfter(string(payload), "\n")
	changed := false

	for i := range lines {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "bootstrapToken:") {
			changed = replaceLineValue(lines, i, "bootstrapToken:", token) || changed
			continue
		}

		if !strings.Contains(trimmed, "/var/lib/bashible/bootstrap-token") {
			continue
		}

		if strings.Contains(trimmed, "<<\"EOF\"") && i+1 < len(lines) {
			if lines[i+1] != token+"\n" && lines[i+1] != token {
				lines[i+1] = token + lineEnding(lines[i+1])
				changed = true
			}

			continue
		}

		if !strings.HasPrefix(trimmed, "- path:") && !strings.HasPrefix(trimmed, "path:") {
			continue
		}

		for j := i + 1; j < len(lines); j++ {
			next := strings.TrimSpace(lines[j])
			if strings.HasPrefix(next, "- path:") {
				break
			}

			if strings.HasPrefix(next, "content:") {
				changed = replaceLineValue(lines, j, "content:", token) || changed
				break
			}
		}
	}

	if !changed {
		return payload, false
	}

	return []byte(strings.Join(lines, "")), true
}

func replaceLineValue(lines []string, index int, key, token string) bool {
	indent := lines[index][:len(lines[index])-len(strings.TrimLeft(lines[index], " \t"))]

	updated := indent + key + " " + token + lineEnding(lines[index])
	if lines[index] == updated {
		return false
	}

	lines[index] = updated

	return true
}

func lineEnding(line string) string {
	if strings.HasSuffix(line, "\r\n") {
		return "\r\n"
	}

	if strings.HasSuffix(line, "\n") {
		return "\n"
	}

	return ""
}
