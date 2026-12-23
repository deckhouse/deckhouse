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

package application

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/resourcesize"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
)

func TestToServiceRequests(t *testing.T) {
	const fields = `"cpu":{"cores":2,"coreFraction":"0%"},"memory":{"size":"1024Mi"},"persistentVolumeClaim":{"size":"100Gi"}`
	for _, body := range []string{fields, `"spec":{"instance":{` + fields + `}}`} {
		var requests []v1alpha1.ApplicationResourceRequest
		require.NoError(t, json.Unmarshal([]byte(`[{"kind":"Deployment","name":"web","replicas":3},{"kind":"Postgres","name":"db",`+body+`}]`), &requests))
		converted := toResourceRequests(requests)
		require.Equal(t, &resourcesize.ServiceResources{Cores: ptr.To(int32(2)), CoreFraction: "0%", Memory: "1Gi", Storage: "100Gi"}, converted[1].Service)
		// The settings checksum includes the exact JSON encoding of older requests.
		data, err := json.Marshal(converted[0])
		require.NoError(t, err)
		require.Equal(t, `{"kind":"Deployment","name":"web","replicas":3,"containers":null}`, string(data))
	}
}
