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

package cloudprovider

import (
	"context"
	"errors"
	"fmt"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type SecretReader struct {
	Reader client.Reader
}

func (s SecretReader) GetProviderSecret(ctx context.Context, providerName, ns, name string) (*corev1.Secret, error) {
	if err := normalize.ValidateTrustedNamespace(providerName, ns); err != nil {
		return nil, WithReason(v1alpha1.ReasonInvalidReference, err)
	}

	if name == "" {
		return nil, WithReason(v1alpha1.ReasonInvalidReference, errors.New("provider Secret name is empty"))
	}

	if problems := validation.IsDNS1123Subdomain(ns); len(problems) > 0 {
		return nil, WithReason(v1alpha1.ReasonInvalidReference,
			fmt.Errorf("provider Secret namespace %q is invalid: %v", ns, problems))
	}

	if problems := validation.IsDNS1123Subdomain(name); len(problems) > 0 {
		return nil, WithReason(v1alpha1.ReasonInvalidReference,
			fmt.Errorf("provider Secret name %q is invalid: %v", name, problems))
	}

	secret := &corev1.Secret{}
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, secret); err != nil {
		readErr := fmt.Errorf("get provider Secret %s/%s: %w", ns, name, err)
		switch {
		case apierrors.IsNotFound(err), apierrors.IsInvalid(err):
			return nil, WithReason(v1alpha1.ReasonInvalidReference, readErr)
		case apierrors.IsForbidden(err):
			return nil, WithReason(v1alpha1.ReasonAccessDenied, readErr)
		default:
			return nil, readErr
		}
	}

	return secret, nil
}
