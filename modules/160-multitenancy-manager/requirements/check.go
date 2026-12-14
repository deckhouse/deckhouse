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

// Package requirements gates a Deckhouse update on the namespaces that belong to no project.
//
// DKP 1.78 turns every namespace outside a project, except the system ones, into a project of its
// own. In 1.78.0 to 1.78.4 such a namespace is then changed and deleted only through its Project, and a
// process that creates and deletes namespaces by itself breaks on that; these releases declare the
// requirement in release.yaml. From 1.78.5 on the namespace stays managed through itself until its
// Project is changed, and the release does not declare the requirement, so the update to it is not held.
//
// A requirement is evaluated by the version already INSTALLED. The check therefore ships in 1.77,
// where a hook of the module records the namespaces that 1.78 adopts under NamespacesToBeAdoptedKey.
// From 1.78 on nothing records the value, and the check passes. The checks of a disabled module are not run, so a cluster
// with the module disabled updates whatever its namespaces are.
package requirements

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
)

const (
	// NamespacesToBeAdoptedKey is both the release requirement key and the key of the value the
	// module records. The value is the sorted list of the namespaces that the next release turns into
	// projects.
	//
	// The release that adopts them requires it to be "false": no such namespace is allowed.
	NamespacesToBeAdoptedKey = "multitenancyManagerNamespacesToBeAdopted"

	// namesInMessage is how many namespaces the refusal names. The rest are counted.
	namesInMessage = 10
)

func init() {
	requirements.RegisterCheck(NamespacesToBeAdoptedKey, check)
}

// check compares what a release allows against the namespaces the module recorded.
//
// An absent value passes: either the hook of the module has not run since Deckhouse started, or the
// installed version no longer records it. A value of an unknown form passes too, so that a fault of
// the check never holds an update.
func check(required string, getter requirements.ValueGetter) (bool, error) {
	allowed, err := strconv.ParseBool(required)
	if err != nil {
		return false, fmt.Errorf("parse requirement value %q: %w", required, err)
	}
	if allowed {
		return true, nil
	}

	raw, exists := getter.Get(NamespacesToBeAdoptedKey)
	if !exists {
		return true, nil
	}
	names, ok := raw.([]string)
	if !ok || len(names) == 0 {
		return true, nil
	}

	return false, fmt.Errorf(
		"%s; this release turns %s into a project, "+
			"after which the namespace cannot be deleted directly and the labels the module sets on it cannot be changed, "+
			"so the tools that create and delete namespaces by themselves, for example, Argo CD, stop working; "+
			"either disable the multitenancy-manager module if the cluster does not use projects "+
			"(check with d8 k get projects; the default and deckhouse projects do not count), "+
			"or change these tools to manage Project objects and only then add the projects.deckhouse.io/adopt annotation to %s, "+
			"not both; "+
			"the D8NamespaceToBeAdopted alert shows how to list the namespaces",
		describeNamespaces(names), pronoun(len(names)), definite(len(names)))
}

// describeNamespaces names the namespaces outside projects, at most namesInMessage of them.
func describeNamespaces(names []string) string {
	if len(names) == 1 {
		return fmt.Sprintf("namespace %s belongs to no project", names[0])
	}

	listed := names
	if len(listed) > namesInMessage {
		listed = listed[:namesInMessage]
	}
	more := ""
	if rest := len(names) - len(listed); rest > 0 {
		more = fmt.Sprintf(" and %d more", rest)
	}

	return fmt.Sprintf("%d namespaces belong to no project: %s%s", len(names), strings.Join(listed, ", "), more)
}

// definite refers back to the namespaces named by describeNamespaces with a definite article.
func definite(count int) string {
	if count == 1 {
		return "the namespace"
	}

	return "the namespaces"
}

// pronoun refers back to the namespaces named by describeNamespaces.
func pronoun(count int) string {
	if count == 1 {
		return "it"
	}

	return "each of them"
}
