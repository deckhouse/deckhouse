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

package webhooks

import (
	"context"

	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	cpwebhook "github.com/deckhouse/deckhouse/go_lib/cloud-provider/webhook"
	ycmeta "github.com/deckhouse/deckhouse/modules/030-cloud-provider-yandex/pkg/meta"
	ycval "github.com/deckhouse/deckhouse/modules/030-cloud-provider-yandex/pkg/validation"
	ycadmission "github.com/deckhouse/deckhouse/modules/030-cloud-provider-yandex/pkg/validation/admission"
)

// ModuleValidator validates the resource holding the cloud-provider-yandex settings: the
// ModuleConfig, or the Module with Module v2.
type ModuleValidator struct {
	factory *ycval.AdmissionStateBuilderFactory
	object  *unstructured.Unstructured
}

var (
	_ admission.Validator[*unstructured.Unstructured] = (*ModuleValidator)(nil)
	_ cpwebhook.Registrar                             = (*ModuleValidator)(nil)

	moduleLog = logf.Log.WithName("module")
)

func NewModuleValidator(factory *ycval.AdmissionStateBuilderFactory, object *unstructured.Unstructured) *ModuleValidator {
	return &ModuleValidator{
		factory: factory,
		object:  object,
	}
}

func (v *ModuleValidator) Register(manager ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(manager, v.object).
		WithValidator(v).
		Complete()
}

func (v *ModuleValidator) ValidateCreate(ctx context.Context, obj *unstructured.Unstructured) (admission.Warnings, error) {
	return v.validate(ctx, admissionv1.Create, obj)
}

func (v *ModuleValidator) ValidateUpdate(ctx context.Context, _, newObj *unstructured.Unstructured) (admission.Warnings, error) {
	return v.validate(ctx, admissionv1.Update, newObj)
}

func (v *ModuleValidator) ValidateDelete(ctx context.Context, obj *unstructured.Unstructured) (admission.Warnings, error) {
	return v.validate(ctx, admissionv1.Delete, obj)
}

// shouldValidateModule reports whether the reviewed object belongs to the provider module.
// ModuleConfig and Module are cluster-scoped, so the name alone identifies it.
func (v *ModuleValidator) shouldValidateModule(obj *unstructured.Unstructured) bool {
	return obj.GetName() == ycmeta.ModuleName
}

func (v *ModuleValidator) validate(
	ctx context.Context,
	operation admissionv1.Operation,
	obj *unstructured.Unstructured,
) (admission.Warnings, error) {
	name := obj.GetName()

	if !v.shouldValidateModule(obj) {
		moduleLog.V(2).Info("skipping validation", "reason", "not the provider module", "name", name)
		return nil, nil
	}

	moduleLog.Info(
		"validating resource",
		"operation", operation,
		"resource", obj.GetKind(),
		"name", name,
	)

	// ValidateNodeGroupExternalIPAddresses compares settings.nodes.parameters.externalIPAddresses
	// against the node count of every NodeGroup, so the whole set has to be in the state: the
	// reviewed object here is the ModuleConfig and carries no NodeGroups of its own.
	builder := v.factory.CreateBuilder().AddNodeGroups(ctx)
	if operation != admissionv1.Delete {
		builder = builder.SetModuleConfig(ctx, obj)
	}

	state, err := builder.Build(ctx)
	if err != nil {
		moduleLog.Error(err, "failed to build validation state", "name", name)
		return nil, internalBuildError(err)
	}

	if shouldSkipState(state) {
		moduleLog.V(1).Info("skipping validation during migration")
		return nil, nil
	}

	result := ycadmission.ValidateModuleConfig(state, operation)

	warnings, admissionErr := resultToAdmission(result)
	if admissionErr != nil {
		errorViolations := result.Errors()
		warningViolations := result.Warnings()

		moduleLog.Info("validation denied", "errors", len(errorViolations), "warnings", len(warningViolations))
		moduleLog.V(1).Info("validation errors", "errors", violationMessages(errorViolations), "warnings", violationMessages(warningViolations))

		return warnings, admissionErr
	}

	moduleLog.Info(
		"validation allowed",
		"operation", operation,
		"resource", obj.GetKind(),
		"name", name,
	)

	return warnings, nil
}
