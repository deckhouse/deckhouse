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
	"compress/gzip"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	corev1 "k8s.io/api/core/v1"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha3"
)

// ErrReleaseResourcesPresent distinguishes verified workloads or hooks
// from records whose contents or ownership could not be established.
var ErrReleaseResourcesPresent = errors.New("the release still contains resources or hooks")

// WithReleaseLock serializes the retirement of an empty history with an
// install, upgrade or uninstall by this controller.
func (c *Client) WithReleaseLock(project string, work func() error) error {
	defer c.locks.lock(ReleaseName(project))()
	return work()
}

func readRevision(data []byte) (*release.Release, error) {
	raw, err := base64.StdEncoding.DecodeString(string(data))
	if err != nil {
		return nil, fmt.Errorf("invalid Helm encoding")
	}
	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		r, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid compressed release")
		}
		defer r.Close()
		const maxBytes = 16 << 20
		raw, err = io.ReadAll(io.LimitReader(r, maxBytes+1))
		if err != nil || len(raw) > maxBytes {
			return nil, fmt.Errorf("unreadable or oversized release")
		}
	}
	var rel release.Release
	if json.Unmarshal(raw, &rel) != nil {
		return nil, fmt.Errorf("invalid release data")
	}
	return &rel, nil
}

// CheckRevision checks the full chart name, even when the release name
// was shortened. An empty latest manifest says nothing about older ones.
func CheckRevision(project string, sec *corev1.Secret) (int, bool, error) {
	rel, err := verifiedRecord(project, sec)
	if err != nil {
		return 0, false, err
	}
	chart := rel.Chart
	expected := buildEmptyChart(project)
	if chart == nil || chart.Metadata == nil || chart.Metadata.Name != project || chart.Metadata.Version != expected.Metadata.Version || len(chart.Templates) != 1 || chart.Templates[0] == nil || chart.Templates[0].Name != nativeChartTemplate || !bytes.Equal(chart.Templates[0].Data, expected.Templates[0].Data) || len(rel.Config) != 0 || len(chart.Files) != 0 || len(chart.Dependencies()) != 0 {
		return 0, false, fmt.Errorf("unrecognized chart or values")
	}
	if len(rel.Hooks) > 0 {
		return 0, false, ErrReleaseResourcesPresent
	}
	if strings.TrimSpace(rel.Manifest) == "" {
		return rel.Version, false, nil
	}
	objects, err := manifestObjects(rel.Manifest)
	if err != nil || len(objects) == 0 || len(releaseutil.SplitManifests(rel.Manifest)) != len(objects) {
		return 0, false, fmt.Errorf("unreadable release manifest")
	}
	if len(objects) != 1 || objects[0].Kind != "Namespace" || objects[0].APIVersion != "v1" || objects[0].Name != project || objects[0].Namespace != "" {
		return 0, false, ErrReleaseResourcesPresent
	}
	return rel.Version, true, nil
}

func verifiedRecord(project string, sec *corev1.Secret) (*release.Release, error) {
	name := ReleaseName(project)
	labels := sec.Labels
	sum, err := hex.DecodeString(labels[v1alpha3.ReleaseLabelHashsum])
	if err != nil || len(sum) != 16 || sec.Type != "helm.sh/release.v1" || sec.Namespace != ReleaseStorageNamespace || labels["owner"] != "helm" || labels["name"] != name || len(sec.Data) != 1 || sec.UID == "" || sec.ResourceVersion == "" || !sec.DeletionTimestamp.IsZero() || len(sec.Finalizers) > 0 || len(sec.OwnerReferences) > 0 {
		return nil, fmt.Errorf("unverified release metadata")
	}
	rel, err := readRevision(sec.Data["release"])
	if err != nil {
		return nil, err
	}
	ver := strconv.Itoa(rel.Version)
	if rel.Name != name || rel.Version < 1 || !oursReleaseNamespace(rel.Namespace) || sec.Name != "sh.helm.release.v1."+name+".v"+ver || labels["version"] != ver || rel.Info == nil || string(rel.Info.Status) != labels["status"] || rel.Info.Status != release.StatusDeployed && rel.Info.Status != release.StatusSuperseded {
		return nil, fmt.Errorf("inconsistent or unfinished revision")
	}

	if len(rel.Hooks) > 0 {
		return nil, ErrReleaseResourcesPresent
	}
	if rel.Chart == nil || rel.Chart.Metadata == nil || len(rel.Chart.Files) != 0 || len(rel.Chart.Dependencies()) != 0 {
		return nil, fmt.Errorf("release has hooks or unverified chart content")
	}
	return rel, nil
}

// ReturnRevision verifies the actual MTM chart and inputs, not just a release
// name. The caller separately verifies each rendered and live object. Automatic
// migration continues to use the stricter, empty-release-only CheckRevision.
func (c *Client) ReturnRevision(p *v1alpha3.Project, legacy *v1alpha1.ProjectTemplate, raw string, sec *corev1.Secret) (int, string, error) {
	rel, err := verifiedRecord(p.Name, sec)
	if err != nil {
		return 0, "", err
	}
	expected := buildEmptyChart(p.Name)
	sum := hashString(raw)
	if legacy != nil {
		if c == nil {
			return 0, "", fmt.Errorf("the legacy renderer is not available")
		}
		expected = buildChart(c.templates, p.Name)
		values := buildValues(p, legacy, templateParameters(p, legacy))
		sum = helmTextHash(c.templates, values)
		config, err := json.Marshal(values)
		stored, storedErr := json.Marshal(rel.Config)
		if err != nil || storedErr != nil || !bytes.Equal(config, stored) {
			return 0, "", fmt.Errorf("unverified Helm text values")
		}
	} else if len(rel.Config) != 0 {
		return 0, "", fmt.Errorf("unexpected chart values")
	}
	if !sameReturnChart(rel.Chart, expected) || sec.Labels[v1alpha3.ReleaseLabelHashsum] != sum {
		return 0, "", fmt.Errorf("the chart or rendered settings differ from the current template")
	}
	return rel.Version, rel.Manifest, nil
}
func sameReturnChart(stored, expected *chart.Chart) bool {
	if stored.Metadata.Name != expected.Metadata.Name || stored.Metadata.Version != expected.Metadata.Version || len(stored.Templates) != len(expected.Templates) {
		return false
	}
	files := make(map[string][]byte, len(expected.Templates))
	for _, f := range expected.Templates {
		files[f.Name] = f.Data
	}
	for _, f := range stored.Templates {
		if f == nil {
			return false
		}
		data, ok := files[f.Name]
		if !ok || !bytes.Equal(data, f.Data) {
			return false
		}
		delete(files, f.Name)
	}
	return len(files) == 0
}
