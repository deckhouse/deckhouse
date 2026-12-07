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

package helm

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/kube"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
)

// buildRecorder is a KubeClient that records every manifest it builds: an uninstall builds the
// manifest of the objects it deletes.
type buildRecorder struct {
	*kubefake.PrintingKubeClient
	built []string
}

func (r *buildRecorder) Build(reader io.Reader, validate bool) (kube.ResourceList, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	r.built = append(r.built, string(data))
	return r.PrintingKubeClient.Build(bytes.NewReader(data), validate)
}

// A namespace annotated projects.deckhouse.io/adopt goes, with whatever runs in it, into the first
// install of its project. When that install is cut off, the next reconcile rolls back the pending
// revision 1 with an uninstall, which deletes the objects of the revision by kind and name: the
// namespace must not be among them.
func TestClient_RollbackOfAPendingFirstInstallLeavesTheNamespace(t *testing.T) {
	recorder := &buildRecorder{PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard}}
	c := &Client{
		opts:   &options{HistoryMax: 3},
		conf:   &action.Configuration{Releases: storage.Init(driver.NewMemory()), KubeClient: recorder, Log: func(string, ...interface{}) {}},
		logger: logr.Discard(),
	}
	manifest := "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n" +
		"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: proj\n"
	require.NoError(t, c.conf.Releases.Create(&release.Release{
		Name: "proj", Version: 1, Manifest: manifest,
		Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "proj", Version: "0.0.1"}},
		Info:  &release.Info{Status: release.StatusPendingInstall},
	}))

	releases, err := c.conf.Releases.History("proj")
	require.NoError(t, err)
	require.NoError(t, c.rollbackLatestRelease(releases))

	deleted := strings.Join(recorder.built, "\n")
	assert.Contains(t, deleted, "kind: ConfigMap", "the uninstall deletes the other objects of the revision")
	assert.NotContains(t, deleted, "kind: Namespace", "the uninstall must not delete the project namespace")
	_, err = c.conf.Releases.Last("proj")
	require.Error(t, err, "the release is gone after the uninstall")
}
