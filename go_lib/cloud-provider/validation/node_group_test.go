// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package validation

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cpapi "github.com/deckhouse/deckhouse/go_lib/cloud-provider/api"
	cpvalapi "github.com/deckhouse/deckhouse/go_lib/cloud-provider/validation/api"
	testprovider "github.com/deckhouse/deckhouse/go_lib/cloud-provider/validation/internal/testprovider"
)

func masterNodeGroupState(nodeGroups []cpapi.NodeGroup) *testState {
	return &testState{
		NodeGroups: nodeGroups,
	}
}

func validMasterNodeGroup() cpapi.NodeGroup {
	return cpapi.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: "master"},
		Spec: cpapi.NodeGroupSpec{
			NodeType: cpapi.NodeTypeCloudPermanent,
			CloudInstances: &cpapi.CloudInstances{
				ClassReference: &cpapi.ClassReference{
					Kind: "TestInstanceClass",
					Name: "master-dvp",
				},
			},
		},
	}
}

func TestValidateNodeGroupsClassReferenceNilState(t *testing.T) {
	t.Parallel()

	result := ValidateNodeGroupsClassReference[*testprovider.InstanceClass, *testprovider.Settings, *testprovider.ProviderClusterConfig](nil, true)
	if !hasViolationCode(result, cpvalapi.CodeInternalStateNil) {
		t.Fatalf("ValidateNodeGroupsClassReference(nil) = %q, want %s", result.Error(), cpvalapi.CodeInternalStateNil)
	}
}

func TestValidateNodeGroupsClassReferenceSkipsNilCloudInstancesOnMaster(t *testing.T) {
	t.Parallel()

	master := validMasterNodeGroup()
	master.Spec.CloudInstances = nil

	result := ValidateNodeGroupsClassReference(masterNodeGroupState([]cpapi.NodeGroup{master}), true)
	if result.HasErrors() {
		t.Fatalf("ValidateNodeGroupsClassReference() unexpected errors for NodeGroup without CloudInstances: %s", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceRequiresInstanceClassName(t *testing.T) {
	t.Parallel()

	master := validMasterNodeGroup()
	master.Spec.CloudInstances.ClassReference.Name = "  "

	result := ValidateNodeGroupsClassReference(masterNodeGroupState([]cpapi.NodeGroup{master}), true)
	if !hasViolationCode(result, "node_group_class_reference_name_required") {
		t.Fatalf("ValidateNodeGroupsClassReference() = %q", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceRejectsInvalidInstanceClassKind(t *testing.T) {
	t.Parallel()

	master := validMasterNodeGroup()
	master.Spec.CloudInstances.ClassReference.Kind = "AWSInstanceClass"

	state := masterNodeGroupState([]cpapi.NodeGroup{master})
	state.InstanceClasses = []*testprovider.InstanceClass{testInstanceClass("master-dvp", false)}

	result := ValidateNodeGroupsClassReference(state, true)
	if !hasViolationCode(result, CodeNodeGroupInvalidInstanceClassKind) {
		t.Fatalf("ValidateNodeGroupsClassReference() = %q, want %s", result.Error(), CodeNodeGroupInvalidInstanceClassKind)
	}
}

func TestValidateNodeGroupsClassReferenceReportsKindAndNameErrors(t *testing.T) {
	t.Parallel()

	master := validMasterNodeGroup()
	master.Spec.CloudInstances.ClassReference.Kind = "WrongKind"
	master.Spec.CloudInstances.ClassReference.Name = ""

	result := ValidateNodeGroupsClassReference(masterNodeGroupState([]cpapi.NodeGroup{master}), true)
	if !hasViolationCode(result, CodeNodeGroupInvalidInstanceClassKind) {
		t.Fatalf("ValidateNodeGroupsClassReference() = %q, want %s", result.Error(), CodeNodeGroupInvalidInstanceClassKind)
	}
	if !hasViolationCode(result, "node_group_class_reference_name_required") {
		t.Fatalf("ValidateNodeGroupsClassReference() = %q, want missing name", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceRejectsEmptyInstanceClassKind(t *testing.T) {
	t.Parallel()

	master := validMasterNodeGroup()
	master.Spec.CloudInstances.ClassReference.Kind = ""

	state := masterNodeGroupState([]cpapi.NodeGroup{master})
	state.InstanceClasses = []*testprovider.InstanceClass{testInstanceClass("master-dvp", false)}

	result := ValidateNodeGroupsClassReference(state, true)
	if !hasViolationCode(result, CodeNodeGroupInvalidInstanceClassKind) {
		t.Fatalf("ValidateNodeGroupsClassReference() = %q, want %s for an empty kind", result.Error(), CodeNodeGroupInvalidInstanceClassKind)
	}
}

func TestValidateNodeGroupsClassReferenceSuccess(t *testing.T) {
	t.Parallel()

	state := masterNodeGroupState([]cpapi.NodeGroup{validMasterNodeGroup()})
	state.InstanceClasses = []*testprovider.InstanceClass{testInstanceClass("master-dvp", false)}

	result := ValidateNodeGroupsClassReference(state, true)
	if result.HasErrors() {
		t.Fatalf("ValidateNodeGroupsClassReference() unexpected errors: %s", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceSkipsNilCloudInstancesOnWorker(t *testing.T) {
	t.Parallel()

	state := masterNodeGroupState([]cpapi.NodeGroup{
		validMasterNodeGroup(),
		{
			ObjectMeta: metav1.ObjectMeta{Name: "worker"},
			Spec:       cpapi.NodeGroupSpec{NodeType: cpapi.NodeTypeCloudPermanent},
		},
	})
	state.InstanceClasses = []*testprovider.InstanceClass{testInstanceClass("master-dvp", false)}

	result := ValidateNodeGroupsClassReference(state, true)
	if result.HasErrors() {
		t.Fatalf("ValidateNodeGroupsClassReference() unexpected errors for worker without CloudInstances: %s", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceSkipsNonCloudPermanentNodeGroups(t *testing.T) {
	t.Parallel()

	state := masterNodeGroupState([]cpapi.NodeGroup{
		validMasterNodeGroup(),
		{
			ObjectMeta: metav1.ObjectMeta{Name: "static-worker"},
			Spec:       cpapi.NodeGroupSpec{}, // NodeType not set (not CloudPermanent)
		},
	})
	state.InstanceClasses = []*testprovider.InstanceClass{testInstanceClass("master-dvp", false)}

	result := ValidateNodeGroupsClassReference(state, true)
	if result.HasErrors() {
		t.Fatalf("ValidateNodeGroupsClassReference() unexpected errors for non-CloudPermanent NodeGroup: %s", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceRequiresMasterExistence(t *testing.T) {
	t.Parallel()

	master := validMasterNodeGroup()
	master.Spec.CloudInstances.ClassReference.Name = "missing-dvp"

	result := ValidateNodeGroupsClassReference(masterNodeGroupState([]cpapi.NodeGroup{master}), true)
	if !hasViolationCode(result, "instance_class_not_found") {
		t.Fatalf("ValidateNodeGroupsClassReference(verifyExistence=true) = %q, want instance_class_not_found", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceSkipsExistenceInAdmission(t *testing.T) {
	t.Parallel()

	master := validMasterNodeGroup()
	master.Spec.CloudInstances.ClassReference.Name = "missing-dvp"

	result := ValidateNodeGroupsClassReference(masterNodeGroupState([]cpapi.NodeGroup{master}), false)
	if result.HasErrors() {
		t.Fatalf("ValidateNodeGroupsClassReference(verifyExistence=false) = %q, want no existence check", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceEmptyNameDoesNotTriggerNotFound(t *testing.T) {
	t.Parallel()

	master := validMasterNodeGroup()
	master.Spec.CloudInstances.ClassReference.Name = "  "

	result := ValidateNodeGroupsClassReference(masterNodeGroupState([]cpapi.NodeGroup{master}), true)
	if hasViolationCode(result, "instance_class_not_found") {
		t.Fatalf("ValidateNodeGroupsClassReference() = %q, want no instance_class_not_found for empty name", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceIteratesAllNodeGroups(t *testing.T) {
	t.Parallel()

	state := masterNodeGroupState([]cpapi.NodeGroup{
		validMasterNodeGroup(),
		{
			ObjectMeta: metav1.ObjectMeta{Name: "worker"},
			Spec: cpapi.NodeGroupSpec{
				NodeType: cpapi.NodeTypeCloudPermanent,
				CloudInstances: &cpapi.CloudInstances{
					ClassReference: &cpapi.ClassReference{Kind: "TestInstanceClass", Name: "worker-dvp"},
				},
			},
		},
	})
	state.InstanceClasses = []*testprovider.InstanceClass{testInstanceClass("master-dvp", false)}

	result := ValidateNodeGroupsClassReference(state, true)
	if !hasViolationCode(result, "instance_class_not_found") {
		t.Fatalf("ValidateNodeGroupsClassReference() = %q, want instance_class_not_found for worker-dvp", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceSkipsNilClassReferenceOnMaster(t *testing.T) {
	t.Parallel()

	master := validMasterNodeGroup()
	master.Spec.CloudInstances = &cpapi.CloudInstances{}

	result := ValidateNodeGroupsClassReference(masterNodeGroupState([]cpapi.NodeGroup{master}), true)
	if result.HasErrors() {
		t.Fatalf("ValidateNodeGroupsClassReference() unexpected errors for NodeGroup without classReference: %s", result.Error())
	}
}

func TestValidateNodeGroupsClassReferenceAllowsNonCloudPermanentWithoutCloudInstances(t *testing.T) {
	t.Parallel()

	state := masterNodeGroupState([]cpapi.NodeGroup{
		validMasterNodeGroup(),
		{
			ObjectMeta: metav1.ObjectMeta{Name: "static-worker"},
			Spec:       cpapi.NodeGroupSpec{}, // NodeType not set (not CloudPermanent)
		},
	})
	state.InstanceClasses = []*testprovider.InstanceClass{testInstanceClass("master-dvp", false)}

	result := ValidateNodeGroupsClassReference(state, true)
	if result.HasErrors() {
		t.Fatalf("ValidateNodeGroupsClassReference() unexpected errors for non-CloudPermanent NodeGroup without CloudInstances: %s", result.Error())
	}
}

func TestValidateMasterNodeGroupPresenceNilState(t *testing.T) {
	t.Parallel()

	result := ValidateMasterNodeGroupPresence[*testprovider.InstanceClass, *testprovider.Settings, *testprovider.ProviderClusterConfig](nil)
	if !hasViolationCode(result, cpvalapi.CodeInternalStateNil) {
		t.Fatalf("ValidateMasterNodeGroupPresence(nil) = %q, want %s", result.Error(), cpvalapi.CodeInternalStateNil)
	}
}

func TestValidateMasterNodeGroupPresenceRequiresMaster(t *testing.T) {
	t.Parallel()

	result := ValidateMasterNodeGroupPresence(masterNodeGroupState(nil))
	if !hasViolationCode(result, "master_node_group_required") {
		t.Fatalf("ValidateMasterNodeGroupPresence() = %q, want master_node_group_required", result.Error())
	}
}

func TestValidateMasterNodeGroupPresenceSuccess(t *testing.T) {
	t.Parallel()

	result := ValidateMasterNodeGroupPresence(masterNodeGroupState([]cpapi.NodeGroup{validMasterNodeGroup()}))
	if result.HasErrors() {
		t.Fatalf("ValidateMasterNodeGroupPresence() unexpected errors: %s", result.Error())
	}
}
