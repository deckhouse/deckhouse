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

package schema

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	sigsyaml "sigs.k8s.io/yaml"
)

func TestInstanceClassReferenceKindPattern(t *testing.T) {
	raw, err := os.ReadFile("../../../../../crds/instance.yaml")
	require.NoError(t, err)

	crd := &apiextensionsv1.CustomResourceDefinition{}
	require.NoError(t, sigsyaml.Unmarshal(raw, crd))

	versions := []struct {
		name         string
		rootProperty string
	}{
		{name: "v1alpha2", rootProperty: "spec"},
		{name: "v1alpha1", rootProperty: "status"},
	}

	validKinds := []string{
		"OpenStackInstanceClass",
		"GCPInstanceClass",
		"VsphereInstanceClass",
		"AWSInstanceClass",
		"YandexInstanceClass",
		"AzureInstanceClass",
		"VCDInstanceClass",
		"ZvirtInstanceClass",
		"DynamixInstanceClass",
		"HuaweiCloudInstanceClass",
		"DVPInstanceClass",
		"BareMetalInstanceClass",
		"SelectelInstanceClass",
		"VKCloud2InstanceClass",
	}
	invalidKinds := []string{
		"awsInstanceClass",
		"AWSClass",
		"",
		"AWS InstanceClass",
		"InstanceClass",
	}

	for _, version := range versions {
		t.Run(version.name, func(t *testing.T) {
			kindSchema := instanceClassReferenceKindSchema(t, crd, version.name, version.rootProperty)
			require.Empty(t, kindSchema.Enum)
			require.NotEmpty(t, kindSchema.Pattern)

			pattern, err := regexp.Compile(kindSchema.Pattern)
			require.NoError(t, err)

			for _, kind := range validKinds {
				require.True(t, pattern.MatchString(kind), "%q must match", kind)
			}

			for _, kind := range invalidKinds {
				require.False(t, pattern.MatchString(kind), "%q must not match", kind)
			}
		})
	}
}

func instanceClassReferenceKindSchema(t *testing.T, crd *apiextensionsv1.CustomResourceDefinition, versionName, rootProperty string) *apiextensionsv1.JSONSchemaProps {
	t.Helper()

	for _, version := range crd.Spec.Versions {
		if version.Name != versionName {
			continue
		}

		require.NotNil(t, version.Schema)

		root, ok := version.Schema.OpenAPIV3Schema.Properties[rootProperty]
		require.True(t, ok, "%s has no %s schema", versionName, rootProperty)
		classReference, ok := root.Properties["classReference"]
		require.True(t, ok, "%s has no %s.classReference schema", versionName, rootProperty)
		kind, ok := classReference.Properties["kind"]
		require.True(t, ok, "%s has no %s.classReference.kind schema", versionName, rootProperty)

		return &kind
	}

	t.Fatalf("CRD has no %s version", versionName)

	return nil
}
