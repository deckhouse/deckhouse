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

package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/yaml"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	"controller/internal/render"
	rolebinding "controller/internal/rolebinding"
)

// fakeHelmClient is a stand-in for *helm.Client. It records the project state passed to the render
// path and lets tests script the apply/analyze outcomes so the up-to-date fallback can be asserted.
type fakeHelmClient struct {
	// deleteCalls counts the Delete calls, the uninstalls of the release.
	deleteCalls int
	// releasedNamespace is the namespace the stored revisions hold while namespaceInRelease is set.
	releasedNamespace *helm.ReleasedNamespace
	seenNamespaces    []v1alpha3.NamespaceStatus
	applyResult       helm.ReleaseOutcome // returned by Upgrade/UpgradeManifests
	analyzeResult     helm.ReleaseOutcome // returned by Analyze{Manifests,Rendered}
	analyzeCalls      int
	seenManifests     string
	upgradeCalls      int
	// reapplies records the reapply argument of every Upgrade and UpgradeManifests call.
	reapplies []bool
	// change, when set, is what an upgrade does to the deployed release: Upgrade and UpgradeManifests
	// hand it to their BeforeUpgrade and return its error.
	change *helm.ReleaseChange
	// upgradeErr is returned after BeforeUpgrade, the way an upgrade that did not deploy fails.
	upgradeErr error
	// current is what CurrentRelease returns.
	current      *helm.ProjectRelease
	currentCalls int
	// renderer renders spec.manifests of a template, as the controller does; without it there is
	// nothing to render.
	renderer *helm.Client
	// forgotMainNamespaceObjects counts the ForgetMainNamespaceObjects calls.
	forgotMainNamespaceObjects int
	keptNamespaceObjects       map[string]struct{}
	// renderedTemplate and renderTemplateErr are what RenderTemplate returns.
	renderedTemplate  string
	renderTemplateErr error
	// noRelease makes the project have no release, as helm.Client sees it: an upgrade of a project not
	// marked to keep its namespace out of the release returns helm.ErrNoRelease. A successful upgrade
	// installs the release.
	noRelease bool
	// namespaceInRelease makes a stored revision hold the main namespace: an upgrade returns
	// helm.ErrNamespaceInRelease until ForgetNamespace.
	// earlierVersion makes an upgrade of a project that is not marked and has a release return
	// helm.ErrNamespaceInRelease, as helm.Client does for a project an earlier version installed. Without
	// it such a project is upgraded as it is, for the tests of what follows the migration.
	earlierVersion     bool
	namespaceInRelease bool
	// forgotNamespace counts the ForgetNamespace calls.
	forgotNamespace int
	// duringUpgrade, when set, runs inside Upgrade and UpgradeManifests, before they return.
	duringUpgrade func(ctx context.Context)
}

func (f *fakeHelmClient) ForgetNamespace(context.Context, string) error {
	f.forgotNamespace++
	f.namespaceInRelease = false
	return nil
}

func (f *fakeHelmClient) ForgetKeptNamespaceObjects(_ context.Context, _ string, kept map[string]struct{}) error {
	f.keptNamespaceObjects = kept
	return nil
}

func (f *fakeHelmClient) ReleasedNamespace(context.Context, string) (*helm.ReleasedNamespace, error) {
	if !f.namespaceInRelease {
		return nil, nil
	}
	if f.releasedNamespace != nil {
		return f.releasedNamespace, nil
	}
	return &helm.ReleasedNamespace{}, nil
}

func (f *fakeHelmClient) ForgetMainNamespaceObjects(context.Context, string) error {
	f.forgotMainNamespaceObjects++
	return nil
}

func (f *fakeHelmClient) RenderTemplate(*v1alpha3.Project, *v1alpha1.ProjectTemplate) (string, error) {
	return f.renderedTemplate, f.renderTemplateErr
}

func (f *fakeHelmClient) RenderManifests(project *v1alpha3.Project, manifests string, parametersSchema map[string]any) (string, error) {
	if f.renderer == nil {
		return "", nil
	}
	return f.renderer.RenderManifests(project, manifests, parametersSchema)
}

func (f *fakeHelmClient) CurrentRelease(context.Context, string) (*helm.ProjectRelease, error) {
	f.currentCalls++
	return f.current, nil
}

func (f *fakeHelmClient) UpgradeManifests(ctx context.Context, project *v1alpha3.Project, manifests string, beforeUpgrade helm.BeforeUpgrade, reapply bool, applyOnce helm.ApplyNamespace) (helm.ReleaseOutcome, error) {
	f.upgradeCalls++
	f.reapplies = append(f.reapplies, reapply)
	f.seenManifests = manifests
	f.seenNamespaces = append([]v1alpha3.NamespaceStatus(nil), project.Status.Namespaces...)
	return f.upgrade(ctx, project, beforeUpgrade, applyOnce)
}

func (f *fakeHelmClient) Upgrade(ctx context.Context, project *v1alpha3.Project, _ *v1alpha1.ProjectTemplate, beforeUpgrade helm.BeforeUpgrade, reapply bool, applyOnce helm.ApplyNamespace) (helm.ReleaseOutcome, error) {
	f.upgradeCalls++
	f.reapplies = append(f.reapplies, reapply)
	return f.upgrade(ctx, project, beforeUpgrade, applyOnce)
}

// applyNamespaceOnce applies the namespace as the template makes it the way the post-renderer of
// helm.Client does, before the release is recorded, and returns the outcome without it.
func applyNamespaceOnce(ctx context.Context, outcome helm.ReleaseOutcome, applyOnce helm.ApplyNamespace) (helm.ReleaseOutcome, error) {
	if applyOnce == nil || outcome.NamespaceOnce == nil {
		return outcome, nil
	}
	if err := applyOnce(ctx, outcome.NamespaceOnce.DeepCopy()); err != nil {
		return helm.ReleaseOutcome{}, err
	}
	outcome.NamespaceOnce = nil
	return outcome, nil
}

func (f *fakeHelmClient) upgrade(ctx context.Context, project *v1alpha3.Project, beforeUpgrade helm.BeforeUpgrade, applyOnce helm.ApplyNamespace) (helm.ReleaseOutcome, error) {
	switch {
	case f.noRelease && !project.NamespaceOutsideRelease():
		return helm.ReleaseOutcome{}, helm.ErrNoRelease
	case f.earlierVersion && !f.noRelease && !project.NamespaceOutsideRelease(), f.namespaceInRelease:
		return helm.ReleaseOutcome{}, helm.ErrNamespaceInRelease
	}
	defer func() { f.noRelease = false }()
	if f.duringUpgrade != nil {
		f.duringUpgrade(ctx)
	}
	if f.change != nil && beforeUpgrade != nil {
		if err := beforeUpgrade(ctx, *f.change); err != nil {
			return helm.ReleaseOutcome{}, err
		}
	}
	outcome, err := applyNamespaceOnce(ctx, f.applyResult, applyOnce)
	if err != nil {
		return helm.ReleaseOutcome{}, err
	}
	if f.upgradeErr != nil {
		return helm.ReleaseOutcome{}, f.upgradeErr
	}
	return outcome, nil
}

func (f *fakeHelmClient) AnalyzeRendered(*v1alpha3.Project, *v1alpha1.ProjectTemplate) (helm.ReleaseOutcome, error) {
	f.analyzeCalls++
	return f.analyzeResult, nil
}

func (f *fakeHelmClient) AnalyzeManifests(*v1alpha3.Project, string) (helm.ReleaseOutcome, error) {
	f.analyzeCalls++
	return f.analyzeResult, nil
}

func (f *fakeHelmClient) Delete(context.Context, string) error {
	f.deleteCalls++
	return nil
}

func structuredTemplate() *v1alpha2.ProjectTemplate {
	return &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "tmpl"},
		Spec: v1alpha2.ProjectTemplateSpec{
			NetworkPolicy: &v1alpha2.NetworkPolicySpec{Mode: v1alpha2.LiteralParam(v1alpha2.NetworkPolicyModeIsolated)},
		},
	}
}

// appliedNamespace records an apply or a create of a Namespace: its field manager, the labels and
// annotations it carries and the UID it names.
type appliedNamespace struct {
	owner       string
	name        string
	labels      map[string]string
	annotations map[string]string
	uid         types.UID
	create      bool
}

// namespaceApplies emulates server-side apply and create of Namespaces as the API server handles them,
// which the fake client does not: a create gives the namespace newUID, an apply that names a UID is
// refused with a conflict when the namespace is missing or has another UID, an apply without one creates
// a missing namespace with newUID, and otherwise an apply merges its labels and annotations into the live
// namespace. An apply makes the apply entry of its field manager in managedFields own exactly its labels
// and annotations, as the API server does. Every apply and create is recorded in applies when it is not
// nil. Other writes go to the client as they are.
func namespaceApplies(applies *[]appliedNamespace, newUID string) interceptor.Funcs {
	record := func(entry appliedNamespace) {
		if applies != nil {
			*applies = append(*applies, entry)
		}
	}
	return withApplyAsPatch(interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, object client.Object, patch client.Patch, opts ...client.PatchOption) error {
			applied, ok := object.(*unstructured.Unstructured)
			if !ok || patch.Type() != types.ApplyPatchType || applied.GetKind() != "Namespace" {
				return c.Patch(ctx, object, patch, opts...)
			}
			options := new(client.PatchOptions)
			options.ApplyOptions(opts)
			record(appliedNamespace{owner: options.FieldManager, name: applied.GetName(),
				labels: applied.GetLabels(), annotations: applied.GetAnnotations(), uid: applied.GetUID()})
			live := new(corev1.Namespace)
			switch err := c.Get(ctx, client.ObjectKey{Name: applied.GetName()}, live); {
			case apierrors.IsNotFound(err) && applied.GetUID() != "":
				return apierrors.NewConflict(corev1.Resource("namespaces"), applied.GetName(), errors.New("precondition failed: UID in precondition: "+string(applied.GetUID())+", UID in object meta: "))
			case apierrors.IsNotFound(err):
				live = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: applied.GetName(), UID: types.UID(newUID), Labels: applied.GetLabels(), Annotations: applied.GetAnnotations()}}
				ownApply(live, options.FieldManager, applied)
				if err := c.Create(ctx, live); err != nil {
					return err
				}
			case err != nil:
				return err
			case applied.GetUID() != "" && applied.GetUID() != live.UID:
				return apierrors.NewConflict(corev1.Resource("namespaces"), applied.GetName(), errors.New("precondition failed: UID in precondition: "+string(applied.GetUID())+", UID in object meta: "+string(live.UID)))
			default:
				before := live.DeepCopy()
				if live.Labels == nil {
					live.Labels = map[string]string{}
				}
				if live.Annotations == nil {
					live.Annotations = map[string]string{}
				}
				maps.Copy(live.Labels, applied.GetLabels())
				maps.Copy(live.Annotations, applied.GetAnnotations())
				ownApply(live, options.FieldManager, applied)
				if err := c.Patch(ctx, live, client.MergeFrom(before)); err != nil {
					return err
				}
			}
			// The response of an apply is the live object.
			applied.SetUID(live.UID)
			applied.SetLabels(live.Labels)
			applied.SetAnnotations(live.Annotations)
			applied.SetResourceVersion(live.ResourceVersion)
			return nil
		},
		Create: func(ctx context.Context, c client.WithWatch, object client.Object, opts ...client.CreateOption) error {
			created, ok := object.(*corev1.Namespace)
			if !ok {
				return c.Create(ctx, object, opts...)
			}
			options := new(client.CreateOptions)
			options.ApplyOptions(opts)
			record(appliedNamespace{owner: options.FieldManager, name: created.Name,
				labels: maps.Clone(created.Labels), annotations: maps.Clone(created.Annotations), create: true})
			created.UID = types.UID(newUID)
			return c.Create(ctx, created, opts...)
		},
	})
}

// ownApply makes the apply entry of the field manager owner in the managedFields of the namespace own
// the labels and annotations of applied, as a server-side apply does.
func ownApply(namespace *corev1.Namespace, owner string, applied *unstructured.Unstructured) {
	entries := slices.DeleteFunc(namespace.ManagedFields, func(entry metav1.ManagedFieldsEntry) bool {
		return entry.Manager == owner && entry.Operation == metav1.ManagedFieldsOperationApply
	})
	namespace.ManagedFields = append(entries, applyEntry(owner, applied.GetLabels(), applied.GetAnnotations()))
}

// applyEntry is the managedFields entry of a server-side apply by owner of the labels and annotations.
func applyEntry(owner string, labels, annotations map[string]string) metav1.ManagedFieldsEntry {
	owned := func(keys map[string]string) map[string]any {
		fields := make(map[string]any, len(keys))
		for key := range keys {
			fields["f:"+key] = map[string]any{}
		}
		return fields
	}
	metadata := map[string]any{}
	if len(labels) > 0 {
		metadata["f:labels"] = owned(labels)
	}
	if len(annotations) > 0 {
		metadata["f:annotations"] = owned(annotations)
	}
	entry := metav1.ManagedFieldsEntry{Manager: owner, Operation: metav1.ManagedFieldsOperationApply, APIVersion: "v1", FieldsType: "FieldsV1"}
	if len(metadata) > 0 {
		raw, err := json.Marshal(map[string]any{"f:metadata": metadata})
		if err != nil {
			panic(err)
		}
		entry.FieldsV1 = &metav1.FieldsV1{Raw: raw}
	}
	return entry
}

// adoptedProjectManager builds a manager over the given objects whose client handles the applies and
// creates of Namespaces as namespaceApplies does and records them.
func adoptedProjectManager(t *testing.T, newUID string, objs ...client.Object) (*Manager, client.Client, *[]appliedNamespace) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	applies := new([]appliedNamespace)
	c := ownershipFixture(scheme).WithObjects(objs...).WithStatusSubresource(&v1alpha3.Project{}).
		WithInterceptorFuncs(namespaceApplies(applies, newUID)).Build()
	return New(c, &fakeHelmClient{}, logr.Discard()), c, applies
}

func adoptedProject(uid string) *v1alpha3.Project {
	return &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name: "proj",
		Annotations: map[string]string{
			v1alpha3.ProjectAnnotationAdoptedNamespaceUID:     uid,
			v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true",
		},
	}}
}

// outsideReleaseProject is a project made by hand whose main namespace stays out of its release.
func outsideReleaseProject() *v1alpha3.Project {
	return &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name:        "proj",
		Annotations: map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"},
	}}
}

func renderedAdoptedNamespace() *unstructured.Unstructured {
	namespace := new(unstructured.Unstructured)
	namespace.SetAPIVersion("v1")
	namespace.SetKind("Namespace")
	namespace.SetName("proj")
	namespace.SetLabels(map[string]string{
		v1alpha3.ResourceLabelHeritage: v1alpha3.ResourceHeritageMultitenancy,
		v1alpha3.ResourceLabelProject:  "proj",
		v1alpha3.ResourceLabelTemplate: "tmpl",
		v1alpha3.NamespaceLabelAdopted: "true",
	})
	return namespace
}

// The namespace of an adopted project stays out of its release, so the controller applies the labels
// and annotations of the project to it, both when the release changed and when it was up to date.
func TestUpgradeResources_AppliesTheNamespaceOfAnAdoptedProject(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(fmt.Sprintf("release applied %v", applied), func(t *testing.T) {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj", Labels: map[string]string{helm.ResourceLabelManagedBy: "pulumi"}}}
			project := adoptedProject("uid-proj")
			m, _, applies := adoptedProjectManager(t, "", ns, project)
			fh := &fakeHelmClient{
				applyResult:   helm.ReleaseOutcome{Applied: applied, Namespace: renderedAdoptedNamespace()},
				analyzeResult: helm.ReleaseOutcome{Namespace: renderedAdoptedNamespace()},
			}
			m.helmClient = fh

			_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
			require.NoError(t, err)

			main := appliesOf(*applies, mainNamespaceFieldOwner)
			require.Len(t, main, 1)
			assert.Equal(t, renderedAdoptedNamespace().GetLabels(), main[0].labels)
			assert.Len(t, appliesOf(*applies, keepFieldOwner), 1, "keep has a field manager of its own")
		})
	}
}

// The namespace of an adopted project is gone: the release does not hold it, so the controller creates
// it before the upgrade, under a field manager of its own, and records the UID of the new namespace on
// the Project.
func TestUpgradeResources_CreatesTheMissingNamespaceOfAnAdoptedProject(t *testing.T) {
	project := adoptedProject("uid-old")
	m, c, applies := adoptedProjectManager(t, "uid-new", project)
	fh := &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
	m.helmClient = fh

	_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
	require.NoError(t, err)

	require.Len(t, *applies, 3)
	assert.Equal(t, mainNamespaceCreateFieldOwner, (*applies)[0].owner, "the namespace is created first, by a field manager of its own")
	assert.NotContains(t, (*applies)[0].annotations, helm.ResourcePolicy, "keep is not the create's")
	assert.Equal(t, keepFieldOwner, (*applies)[1].owner)
	assert.Equal(t, mainNamespaceFieldOwner, (*applies)[2].owner)
	assert.Equal(t, []bool{true}, fh.reapplies, "the objects of the release are restored into the new namespace")

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got))
	assert.Equal(t, "uid-new", got.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
}

// staticReader is an apiReader that returns the namespace it holds, whatever was written through the
// client: what a read past the cache sees when a write has not landed.
type staticReader struct {
	client.Reader
	namespace *corev1.Namespace
}

func (r staticReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if ns, ok := obj.(*corev1.Namespace); ok && r.namespace != nil && key.Name == r.namespace.Name {
		r.namespace.DeepCopyInto(ns)
		return nil
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// A new project has no release: it is marked to keep its main namespace out of the release before the
// first install, its namespace is created by the controller and the apply carries the UID of the
// created namespace and the outside-release label.
func TestUpgradeResources_MarksANewProjectBeforeTheFirstInstall(t *testing.T) {
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
	m, c, applies := adoptedProjectManager(t, "uid-new", project)
	current := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, current))
	rendered := renderedAdoptedNamespace()
	rendered.SetLabels(map[string]string{v1alpha3.ResourceLabelProject: "proj", v1alpha3.NamespaceLabelOutsideRelease: "true"})
	fh := &fakeHelmClient{noRelease: true, applyResult: helm.ReleaseOutcome{Applied: true, Namespace: rendered}}
	m.helmClient = fh

	_, err := m.upgradeResources(context.Background(), current, structuredTemplate())
	require.NoError(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got))
	assert.Equal(t, "true", got.Annotations[v1alpha3.ProjectAnnotationNamespaceOutsideRelease])
	assert.Equal(t, got.ResourceVersion, current.ResourceVersion, "the project in hand carries the write")
	assert.NotContains(t, got.Annotations, v1alpha3.ProjectAnnotationAdoptedNamespaceUID, "a project made by hand records no UID")
	assert.Equal(t, 2, fh.upgradeCalls, "the upgrade runs again once the project is marked")

	require.Len(t, *applies, 3)
	assert.True(t, (*applies)[0].create, "the controller creates the namespace")
	assert.Equal(t, "true", (*applies)[0].labels[v1alpha3.NamespaceLabelOutsideRelease])
	assert.NotContains(t, (*applies)[0].labels, v1alpha3.ResourceLabelHeritage, "the apply decides the heritage label")
	assert.Equal(t, keepFieldOwner, (*applies)[1].owner)
	assert.Equal(t, mainNamespaceFieldOwner, (*applies)[2].owner)
	assert.Equal(t, types.UID("uid-new"), (*applies)[2].uid, "the apply is for the namespace just created")
}

// The mark is written on the resourceVersion of the project as read: a project changed since then is
// not marked, and its next reconcile decides again.
func TestUpgradeResources_DoesNotMarkAProjectChangedSinceItWasRead(t *testing.T) {
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
	m, c, _ := adoptedProjectManager(t, "uid-new", project)
	stale := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, stale))
	changed := stale.DeepCopy()
	changed.Labels = map[string]string{"team": "a"}
	require.NoError(t, c.Update(context.Background(), changed))
	m.helmClient = &fakeHelmClient{noRelease: true}

	_, err := m.upgradeResources(context.Background(), stale, structuredTemplate())
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err), err.Error())

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got))
	assert.NotContains(t, got.Annotations, v1alpha3.ProjectAnnotationNamespaceOutsideRelease)
}

// A project made by hand whose namespace another Helm release owns is refused while the namespace does
// not carry the label of the project; once the project took the namespace, the release does not stop it,
// so a project an earlier version left in HelmOwnership on a namespace it had taken starts working. A
// project made for an existing namespace takes it as it is.
func TestRefuseForeignRelease_OnlyBeforeTheProjectTakesTheNamespace(t *testing.T) {
	foreign := map[string]string{helm.ResourceAnnotationReleaseName: "app", helm.ResourceAnnotationReleaseNamespace: "proj"}
	cases := []struct {
		name    string
		labels  map[string]string
		project *v1alpha3.Project
		refused bool
	}{
		{name: "not taken yet", project: outsideReleaseProject(), refused: true},
		{name: "made by an earlier version, not taken yet", project: &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}, refused: true},
		{name: "made by an earlier version, taken", labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"},
			project: &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}},
		{name: "taken", labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}, project: outsideReleaseProject()},
		{name: "adopted", project: adoptedProject("uid-proj")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj", Labels: tc.labels, Annotations: foreign}}
			m, _, _ := adoptedProjectManager(t, "", ns, tc.project)

			err := m.refuseForeignRelease(context.Background(), tc.project)
			if tc.refused {
				assert.ErrorIs(t, err, helm.ErrForeignRelease)
				return
			}
			assert.NoError(t, err)
		})
	}
}

// appliesOf returns the applies and creates of the namespace made by the field manager owner, in order.
func appliesOf(applies []appliedNamespace, owner string) []appliedNamespace {
	var of []appliedNamespace
	for _, applied := range applies {
		if applied.owner == owner {
			of = append(of, applied)
		}
	}
	return of
}

// stampedNamespace is the main namespace of a project an earlier version installed with the namespace in
// its release: labelled with the project and stamped with the Helm ownership metadata of the release.
func stampedNamespace(extra map[string]string) *corev1.Namespace {
	labels := map[string]string{helm.ResourceLabelManagedBy: helm.ManagedByHelm, v1alpha3.ResourceLabelProject: "proj"}
	maps.Copy(labels, extra)
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj", Labels: labels,
		Annotations: map[string]string{helm.ResourceAnnotationReleaseName: "proj", helm.ResourceAnnotationReleaseNamespace: ""}}}
}

// Every project an earlier version installed leaves its release: its namespace gets keep confirmed past
// the cache, loses the stamp of the release, every revision lets go of it, and the project is marked
// last; the upgrade then runs without the namespace and the controller applies it. The paths differ in
// what the earlier version left; none of them deletes or creates the namespace. Which fields of the
// namespace pass to the apply, an unmanaged main namespace included, the adoption package tests on the
// structured-merge-diff rules of the API server.
func TestUpgradeResources_TakesEveryProjectOfAnEarlierVersionOutOfItsRelease(t *testing.T) {
	tests := []struct {
		name    string
		project *v1alpha3.Project
		ns      *corev1.Namespace
		// held is whether a stored revision holds the namespace
		held bool
	}{
		{name: "a project made by hand, the namespace in its release", project: &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}},
			ns: stampedNamespace(nil), held: true},
		{name: "a namespace adopted by 1.78.0-1.78.4, its managed-by label overwritten by the stamp",
			project: &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", Annotations: map[string]string{"projects.deckhouse.io/adopt": "true"}}},
			ns:      stampedNamespace(nil), held: true},
		{name: "a namespace the release never held", project: &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}},
			ns: &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj", Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			m, c, applies := adoptedProjectManager(t, "", tt.ns, tt.project)
			current := storedProject(t, c)
			fh := &fakeHelmClient{earlierVersion: true, namespaceInRelease: tt.held, applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
			m.helmClient = fh

			_, err := m.upgradeResources(ctx, current, structuredTemplate())
			require.NoError(t, err)

			got := storedProject(t, c)
			assert.True(t, got.NamespaceOutsideRelease(), "the project is marked")
			assert.Equal(t, 1, fh.forgotNamespace, "every revision lets go of the namespace")
			assert.Equal(t, 2, fh.upgradeCalls, "the upgrade runs again once the project is marked")
			require.NotEmpty(t, *applies)
			assert.Equal(t, keepFieldOwner, (*applies)[0].owner, "keep comes first")
			assert.Equal(t, mainNamespaceFieldOwner, (*applies)[len(*applies)-1].owner, "the controller applies the namespace")
			for _, applied := range *applies {
				assert.False(t, applied.create, "the namespace is not created again")
				assert.Equal(t, types.UID("uid-proj"), applied.uid)
			}
			live := new(corev1.Namespace)
			require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, live))
			assert.Equal(t, types.UID("uid-proj"), live.UID)
			assert.Equal(t, helm.ResourcePolicyKeep, live.Annotations[helm.ResourcePolicy])
			assert.False(t, helm.HasOwnReleaseStamp(live, "proj"), "the stamp of the release goes")
			assert.NotContains(t, live.Labels, helm.ResourceLabelManagedBy)
		})
	}
}

// A project that is being deleted is not migrated: its deletion takes the namespace out of the release.
func TestUpgradeResources_DoesNotMigrateAProjectBeingDeleted(t *testing.T) {
	now := metav1.Now()
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", DeletionTimestamp: &now, Finalizers: []string{v1alpha3.ProjectFinalizer}}}
	m, c, applies := adoptedProjectManager(t, "", stampedNamespace(nil), project)
	fh := &fakeHelmClient{earlierVersion: true, namespaceInRelease: true}
	m.helmClient = fh

	_, err := m.upgradeResources(context.Background(), storedProject(t, c), structuredTemplate())
	require.NoError(t, err)

	assert.False(t, storedProject(t, c).NamespaceOutsideRelease())
	assert.Zero(t, fh.forgotNamespace)
	assert.Empty(t, *applies)
}

// The migration stops at a step that fails and starts over on the next reconcile; a step that is done
// changes nothing when it runs again, and the project is marked only once the namespace left the release.
func TestUpgradeResources_MigratesAgainAfterAStepFailed(t *testing.T) {
	t.Run("keep is not confirmed yet", func(t *testing.T) {
		ns := stampedNamespace(nil)
		m, c, _ := adoptedProjectManager(t, "", ns, &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}})
		reader := m.apiReader
		m.apiReader = staticReader{Reader: reader, namespace: ns.DeepCopy()}
		fh := &fakeHelmClient{earlierVersion: true, namespaceInRelease: true, applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
		m.helmClient = fh

		_, err := m.upgradeResources(context.Background(), storedProject(t, c), structuredTemplate())
		require.Error(t, err)
		assert.Zero(t, fh.forgotNamespace, "the revisions keep the namespace")
		assert.False(t, storedProject(t, c).NamespaceOutsideRelease(), "the project is not marked")

		m.apiReader = reader
		_, err = m.upgradeResources(context.Background(), storedProject(t, c), structuredTemplate())
		require.NoError(t, err)
		assert.Equal(t, 1, fh.forgotNamespace)
		assert.True(t, storedProject(t, c).NamespaceOutsideRelease())
	})

	t.Run("the project changed before the mark", func(t *testing.T) {
		m, c, _ := adoptedProjectManager(t, "", stampedNamespace(nil), &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}})
		stale := storedProject(t, c)
		changed := stale.DeepCopy()
		changed.Labels = map[string]string{"team": "a"}
		require.NoError(t, c.Update(context.Background(), changed))
		fh := &fakeHelmClient{earlierVersion: true, namespaceInRelease: true, applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
		m.helmClient = fh

		_, err := m.upgradeResources(context.Background(), stale, structuredTemplate())
		require.Error(t, err)
		assert.True(t, apierrors.IsConflict(err), err.Error())
		assert.Equal(t, 1, fh.forgotNamespace, "the namespace left the release before the mark")
		assert.False(t, storedProject(t, c).NamespaceOutsideRelease())

		_, err = m.upgradeResources(context.Background(), storedProject(t, c), structuredTemplate())
		require.NoError(t, err)
		assert.True(t, storedProject(t, c).NamespaceOutsideRelease())
		assert.Equal(t, 2, fh.forgotNamespace, "letting go of the namespace again changes nothing")
	})
}

// installOnceHelm is a Helm client that records the release on its first upgrade, the first install, which
// hands out the main namespace as the template makes it; every later upgrade finds the release up to date.
type installOnceHelm struct {
	*fakeHelmClient
	once     *unstructured.Unstructured
	recorded bool
}

func (h *installOnceHelm) UpgradeManifests(ctx context.Context, project *v1alpha3.Project, manifests string, beforeUpgrade helm.BeforeUpgrade, reapply bool, applyOnce helm.ApplyNamespace) (helm.ReleaseOutcome, error) {
	if h.recorded {
		return helm.ReleaseOutcome{Applied: false}, nil
	}
	outcome, err := applyNamespaceOnce(ctx, helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace(), NamespaceOnce: h.once.DeepCopy()}, applyOnce)
	if err != nil {
		return helm.ReleaseOutcome{}, err
	}
	h.recorded = true
	return outcome, nil
}

// The main namespace as the template makes it is applied once, by the first install. An apply that did
// not happen after the install was recorded -- the leader killed right after the last write of Helm, or
// the apply refused -- was never made up for: the next reconcile finds the release up to date, and the
// namespace stayed without the labels of the template for good. The apply goes before the release is
// recorded, so a release that is recorded has it.
func TestUpgradeResources_AppliesTheNamespaceOnceBeforeTheReleaseIsRecorded(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj"}}
	project := outsideReleaseProject()
	m, c, applies := adoptedProjectManager(t, "", ns, project)
	once := renderedAdoptedNamespace()
	once.SetLabels(map[string]string{v1alpha3.ResourceLabelProject: "proj", "team": "a"})
	m.helmClient = &installOnceHelm{fakeHelmClient: &fakeHelmClient{analyzeResult: helm.ReleaseOutcome{Namespace: renderedAdoptedNamespace()}}, once: once}
	refused := false
	m.client = interceptor.NewClient(c.(client.WithWatch), withApplyAsPatch(interceptor.Funcs{
		Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			options := new(client.PatchOptions)
			options.ApplyOptions(opts)
			if options.FieldManager == mainNamespaceCreateFieldOwner && !refused {
				refused = true
				return apierrors.NewServiceUnavailable("the API server is restarting")
			}
			return cl.Patch(ctx, obj, patch, opts...)
		},
	}))

	_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
	require.Error(t, err, "the apply of the namespace as the template makes it is refused")
	_, err = m.upgradeResources(context.Background(), project, structuredTemplate())
	require.NoError(t, err)

	live := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, live))
	assert.Equal(t, "a", live.Labels["team"], "the namespace gets the labels of the template")
	owners := make([]string, 0, len(*applies))
	for _, applied := range *applies {
		owners = append(owners, applied.owner)
	}
	assert.Contains(t, owners, mainNamespaceCreateFieldOwner)
}

// The namespace of a Helm release other than the project's -- a chart that created it -- does not get the
// keep annotation: no release of the project ever holds it, and keep would change what an upgrade of that
// release does to it. A namespace that names no release, or the release of the project, gets it.
func TestUpgradeResources_DoesNotKeepTheNamespaceOfAForeignRelease(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		keep        bool
	}{
		{name: "another release", annotations: map[string]string{helm.ResourceAnnotationReleaseName: "lab-ns2", helm.ResourceAnnotationReleaseNamespace: "lab"}},
		{name: "another release in the storage namespace", annotations: map[string]string{helm.ResourceAnnotationReleaseName: "other", helm.ResourceAnnotationReleaseNamespace: ""}},
		{name: "another release, keep put there by the create of the namespace", annotations: map[string]string{
			helm.ResourceAnnotationReleaseName: "lab-ns2", helm.ResourceAnnotationReleaseNamespace: "lab", helm.ResourcePolicy: helm.ResourcePolicyKeep}},
		{name: "no release", keep: true},
		{name: "the release of the project", annotations: map[string]string{helm.ResourceAnnotationReleaseName: "proj", helm.ResourceAnnotationReleaseNamespace: ""}, keep: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj", Annotations: tt.annotations}}
			if tt.annotations[helm.ResourcePolicy] == helm.ResourcePolicyKeep {
				entry := applyEntry(mainNamespaceCreateFieldOwner, nil, map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})
				entry.Operation = metav1.ManagedFieldsOperationUpdate
				ns.ManagedFields = []metav1.ManagedFieldsEntry{entry}
			}
			project := adoptedProject("uid-proj")
			m, c, applies := adoptedProjectManager(t, "", ns, project)
			rendered := renderedAdoptedNamespace()
			rendered.SetAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})
			m.helmClient = &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true, Namespace: rendered, NamespaceOnce: rendered.DeepCopy()}}

			_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
			require.NoError(t, err)

			if tt.keep {
				assert.Len(t, appliesOf(*applies, keepFieldOwner), 1, "keep is applied under its own field manager")
			} else {
				assert.Empty(t, appliesOf(*applies, keepFieldOwner))
				for _, applied := range *applies {
					assert.NotContains(t, applied.annotations, helm.ResourcePolicy, applied.owner)
				}
			}
			live := new(corev1.Namespace)
			require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, live))
			_, kept := live.Annotations[helm.ResourcePolicy]
			assert.Equal(t, tt.keep, kept, "the namespace keeps keep only when no other release is named on it")
		})
	}
}

// The namespace was deleted after the reconcile read it: the apply names its UID, so the API server
// refuses it instead of creating an empty namespace without the objects of the release.
func TestUpgradeResources_DoesNotCreateANamespaceDeletedSinceItWasRead(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj"}}
	project := outsideReleaseProject()
	m, c, _ := adoptedProjectManager(t, "uid-new", ns, project)
	m.helmClient = &fakeHelmClient{
		applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()},
		duringUpgrade: func(ctx context.Context) {
			require.NoError(t, c.Delete(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}))
		},
	}

	_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
	require.ErrorIs(t, err, errNamespaceReplaced)

	err = c.Get(context.Background(), client.ObjectKey{Name: "proj"}, new(corev1.Namespace))
	assert.True(t, apierrors.IsNotFound(err), "the namespace must not come back empty")
}

// The namespace was created again by somebody else after the reconcile read it: the apply is refused and
// the new namespace is left as it is.
func TestUpgradeResources_DoesNotApplyANamespaceCreatedAgainSinceItWasRead(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj"}}
	project := outsideReleaseProject()
	m, c, _ := adoptedProjectManager(t, "", ns, project)
	m.helmClient = &fakeHelmClient{
		applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()},
		duringUpgrade: func(ctx context.Context) {
			require.NoError(t, c.Delete(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}))
			require.NoError(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-other", Labels: map[string]string{"owner": "someone"}}}))
		},
	}

	_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
	require.ErrorIs(t, err, errNamespaceReplaced)

	live := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, live))
	assert.Equal(t, map[string]string{"owner": "someone"}, live.Labels)
}

// The namespace the reconcile did not find appeared before the controller created it: the controller
// does not take it, and the next reconcile checks whose it is first.
func TestUpgradeResources_DoesNotTakeANamespaceThatAppearedBeforeTheCreate(t *testing.T) {
	project := outsideReleaseProject()
	m, c, applies := adoptedProjectManager(t, "uid-new", project)
	require.NoError(t, c.Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-other", Labels: map[string]string{"owner": "someone"}}}))
	*applies = nil
	missing := true
	m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Namespace); ok && missing {
				missing = false
				return apierrors.NewNotFound(corev1.Resource("namespaces"), key.Name)
			}
			return cl.Get(ctx, key, obj, opts...)
		},
	})
	fh := &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
	m.helmClient = fh

	_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
	require.ErrorIs(t, err, errNamespaceAppeared)
	assert.Zero(t, fh.upgradeCalls, "nothing is installed into a namespace that is not the project's yet")

	live := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, live))
	assert.Equal(t, map[string]string{"owner": "someone"}, live.Labels)
}

// A marked project whose release holds the namespace -- written by an older controller during a rollout
// -- gets the keep annotation on the namespace, confirmed past the cache, loses the stamp of its release,
// and only then do the revisions let go of the namespace; the upgrade runs again.
func TestUpgradeResources_TakesTheNamespaceOutOfTheReleaseAfterAConfirmedKeep(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj",
		Labels:      map[string]string{helm.ResourceLabelManagedBy: helm.ManagedByHelm, v1alpha3.ResourceLabelProject: "proj"},
		Annotations: map[string]string{helm.ResourceAnnotationReleaseName: "proj", helm.ResourceAnnotationReleaseNamespace: ""}}}
	project := outsideReleaseProject()
	m, c, applies := adoptedProjectManager(t, "", ns, project)
	fh := &fakeHelmClient{namespaceInRelease: true, applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
	m.helmClient = fh

	_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
	require.NoError(t, err)

	require.NotEmpty(t, *applies)
	assert.Equal(t, keepFieldOwner, (*applies)[0].owner)
	assert.Equal(t, types.UID("uid-proj"), (*applies)[0].uid)
	assert.Equal(t, 1, fh.forgotNamespace)
	assert.Equal(t, 2, fh.upgradeCalls)
	live := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, live))
	assert.Equal(t, helm.ResourcePolicyKeep, live.Annotations[helm.ResourcePolicy])
	assert.False(t, helm.HasOwnReleaseStamp(live, "proj"), "the stamp of the release goes")
}

// The read past the cache does not show the keep annotation: the revisions keep the namespace, as an
// upgrade without it in the release would delete it.
func TestUpgradeResources_DoesNotForgetTheNamespaceWithoutAConfirmedKeep(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj", Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
	project := outsideReleaseProject()
	m, _, _ := adoptedProjectManager(t, "", ns, project)
	m.apiReader = staticReader{Reader: m.apiReader, namespace: ns.DeepCopy()}
	fh := &fakeHelmClient{namespaceInRelease: true}
	m.helmClient = fh

	_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
	require.Error(t, err)
	assert.Zero(t, fh.forgotNamespace)
	assert.Equal(t, 1, fh.upgradeCalls)
}

// TestUpgradeResourcesRecomputesOnUpToDate pins the fix for the roleRefs staleness: when the release is
// already up to date (apply short-circuits without post-rendering, Applied=false), upgradeResources
// must analyze the manifests to recover the role refs.
func TestUpgradeResourcesRecomputesOnUpToDate(t *testing.T) {
	m, _ := newManager(t)
	fh := &fakeHelmClient{
		applyResult: helm.ReleaseOutcome{Applied: false},
		analyzeResult: helm.ReleaseOutcome{
			RoleRefs: []helm.BindingRoleRef{{BindingKind: v1alpha3.ProjectRoleBindingKind, BindingName: "b", RoleKind: "ClusterRole", RoleName: "d8:project:admin"}},
		},
	}
	m.helmClient = fh

	refs, err := m.upgradeResources(context.Background(), &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}, structuredTemplate())
	require.NoError(t, err)
	assert.Len(t, refs, 1, "the role refs must be recomputed from the manifests on an up-to-date release")
	assert.Equal(t, 1, fh.analyzeCalls, "an up-to-date release must trigger exactly one manifest analysis")
}

// TestUpgradeResourcesReusesApplyOutcome pins the perf side: when the release IS (re)applied the apply
// post-render already yields the roleRefs, so no second analysis pass runs.
func TestUpgradeResourcesReusesApplyOutcome(t *testing.T) {
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
	m, _ := newManager(t, project)
	fh := &fakeHelmClient{
		applyResult: helm.ReleaseOutcome{
			Applied:  true,
			RoleRefs: []helm.BindingRoleRef{{BindingKind: v1alpha3.ProjectRoleBindingKind, BindingName: "b", RoleKind: "ClusterRole", RoleName: "d8:project:admin"}},
		},
	}
	m.helmClient = fh

	refs, err := m.upgradeResources(context.Background(), project, structuredTemplate())
	require.NoError(t, err)
	assert.Len(t, refs, 1)
	assert.Equal(t, 0, fh.analyzeCalls, "an applied release must not trigger a second post-render pass")
}

// TestUpgradeResourcesReappliesWithoutTheNamespace: on both render paths the release is reapplied
// only while the main namespace of the project is missing. A namespace that is still terminating is
// not reapplied, its objects cannot be created yet; a namespace that is there is upgraded as usual,
// only on a change. A reapply also drops the record of the last apply of spec.manifests.
// A leader cut off between the create of the main namespace of a project out of its release and the
// upgrade of its release left a namespace without the objects of the release, as their release was up to
// date. The namespace the controller created and never applied yet -- it has the entry of the create and
// no apply entry of the namespace apply -- is restored as a namespace that is gone is: the upgrade
// reapplies the release into it. A namespace the apply has reached, or one somebody else created, is not.
func TestUpgradeResources_RestoresANamespaceCreatedButNeverApplied(t *testing.T) {
	entry := func(manager string, operation metav1.ManagedFieldsOperationType) metav1.ManagedFieldsEntry {
		return metav1.ManagedFieldsEntry{Manager: manager, Operation: operation, APIVersion: "v1", FieldsType: "FieldsV1",
			FieldsV1: &metav1.FieldsV1{Raw: []byte(`{"f:metadata":{"f:labels":{"f:projects.deckhouse.io/project":{}}}}`)}}
	}
	tests := []struct {
		name            string
		entries         []metav1.ManagedFieldsEntry
		expected        bool
		appliedOnServer bool
	}{
		{name: "created, never applied", entries: []metav1.ManagedFieldsEntry{entry(mainNamespaceCreateFieldOwner, metav1.ManagedFieldsOperationUpdate)}, expected: true},
		{name: "created and applied", entries: []metav1.ManagedFieldsEntry{
			entry(mainNamespaceCreateFieldOwner, metav1.ManagedFieldsOperationUpdate), entry(mainNamespaceFieldOwner, metav1.ManagedFieldsOperationApply)}},
		{name: "metadata cache still shows only the create", entries: []metav1.ManagedFieldsEntry{entry(mainNamespaceCreateFieldOwner, metav1.ManagedFieldsOperationUpdate)}, appliedOnServer: true},
		{name: "created by somebody else", entries: []metav1.ManagedFieldsEntry{entry("kubectl-create", metav1.ManagedFieldsOperationUpdate)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj", ManagedFields: tt.entries,
				Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj", v1alpha3.NamespaceLabelOutsideRelease: "true"}}}
			project := outsideReleaseProject()
			m, _, _ := adoptedProjectManager(t, "", ns, project)
			if tt.appliedOnServer {
				live := ns.DeepCopy()
				live.ManagedFields = append(live.ManagedFields, entry(mainNamespaceFieldOwner, metav1.ManagedFieldsOperationApply))
				_, server, _ := adoptedProjectManager(t, "", live, project)
				m.apiReader = server
			}
			fh := &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true, Namespace: settledNamespace()}}
			m.helmClient = fh

			_, err := m.upgradeResources(context.Background(), project, structuredTemplate())
			require.NoError(t, err)
			assert.Equal(t, []bool{tt.expected}, fh.reapplies)
		})
	}
}

func TestUpgradeResourcesReappliesWithoutTheNamespace(t *testing.T) {
	legacy := &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy"},
		Spec:       v1alpha2.ProjectTemplateSpec{ResourcesTemplate: "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n"},
	}
	for name, template := range map[string]*v1alpha2.ProjectTemplate{
		"structured": structuredTemplate(),
		"helm text":  legacy,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}

			m, c := newManager(t)
			fh := &fakeHelmClient{}
			m.helmClient = fh

			// missing
			m.manifestsApplied.Store(project.Name, appliedManifests{digest: "d", at: time.Now()})
			_, err := m.upgradeResources(ctx, project, template)
			require.NoError(t, err)
			_, recorded := m.manifestsApplied.Load(project.Name)
			assert.False(t, recorded, "a reapply must drop the record of the last manifests apply")

			// terminating
			terminating := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", Finalizers: []string{"kubernetes"}}}
			require.NoError(t, c.Create(ctx, terminating))
			require.NoError(t, c.Delete(ctx, terminating))
			_, err = m.upgradeResources(ctx, project, template)
			require.NoError(t, err)

			// gone, then there again
			require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, terminating))
			terminating.Finalizers = nil
			require.NoError(t, c.Update(ctx, terminating))
			require.NoError(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}))
			_, err = m.upgradeResources(ctx, project, template)
			require.NoError(t, err)

			assert.Equal(t, []bool{true, false, false}, fh.reapplies,
				"the release is reapplied only while the project namespace is missing")
		})
	}
}

var errBoom = errors.New("boom")

func disabledRole(name string) *rbacv1.ClusterRole {
	return &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Annotations: map[string]string{rolebinding.AnnotationDisabledForProjects: "true"},
		},
	}
}

// deprecatedAlias is a d8:use:role:* alias as user-authz renders it: disabled for project bindings and
// naming the role that replaced it.
func deprecatedAlias(name, replacedBy string) *rbacv1.ClusterRole {
	role := disabledRole(name)
	role.Annotations[rolebinding.AnnotationDeprecatedReplacedBy] = replacedBy
	return role
}

// TestHandleTemplateRendersOntoTheLiveNamespace: the release is rendered onto the project namespace
// as it is in the cluster, so a feature label the namespace already carries keeps its value, and a
// project whose namespace does not exist yet still renders.
func TestHandleTemplateRendersOntoTheLiveNamespace(t *testing.T) {
	tmpl := &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "tmpl"},
		Spec: v1alpha2.ProjectTemplateSpec{
			Features: &v1alpha2.FeaturesSpec{Monitoring: v1alpha2.LiteralParam(true)},
		},
	}
	newProject := func() *v1alpha3.Project {
		return &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "proj"},
			Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "tmpl"},
		}
	}

	t.Run("the namespace carries the label", func(t *testing.T) {
		live := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   "proj",
			Labels: map[string]string{"extended-monitoring.deckhouse.io/enabled": "true"},
		}}
		project := newProject()
		m, _ := newManager(t, tmpl.DeepCopy(), project, live)
		fh := &fakeHelmClient{}
		m.helmClient = fh

		done, err := m.handleTemplate(context.Background(), project)
		require.NoError(t, err)
		require.False(t, done)
		assert.Contains(t, fh.seenManifests, `extended-monitoring.deckhouse.io/enabled: "true"`)
	})

	t.Run("there is no namespace yet", func(t *testing.T) {
		project := newProject()
		m, _ := newManager(t, tmpl.DeepCopy(), project)
		fh := &fakeHelmClient{}
		m.helmClient = fh

		done, err := m.handleTemplate(context.Background(), project)
		require.NoError(t, err)
		require.False(t, done)
		assert.Contains(t, fh.seenManifests, `extended-monitoring.deckhouse.io/enabled: ""`)
	})

	t.Run("the namespace cannot be read", func(t *testing.T) {
		project := newProject()
		scheme := runtime.NewScheme()
		require.NoError(t, corev1.AddToScheme(scheme))
		require.NoError(t, v1alpha1.AddToScheme(scheme))
		require.NoError(t, v1alpha2.AddToScheme(scheme))
		require.NoError(t, v1alpha3.AddToScheme(scheme))
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tmpl.DeepCopy(), project).
			WithStatusSubresource(&v1alpha3.Project{}).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*corev1.Namespace); ok {
						return errors.New("namespace get failed")
					}
					return c.Get(ctx, key, obj, opts...)
				},
			}).Build()
		fh := &fakeHelmClient{}
		m := New(c, fh, logr.Discard())

		done, err := m.handleTemplate(context.Background(), project)
		require.ErrorContains(t, err, "namespace get failed")
		assert.True(t, done)
		assert.Equal(t, 0, fh.upgradeCalls, "a render without the live namespace could rewrite its labels")
		assert.True(t, project.IsConditionFalse(v1alpha3.ProjectConditionProjectResourcesUpgraded))
	})
}

func conditionByType(project *v1alpha3.Project, condName string) *v1alpha3.Condition {
	for i := range project.Status.Conditions {
		if project.Status.Conditions[i].Type == condName {
			return &project.Status.Conditions[i]
		}
	}
	return nil
}

func TestRoleViolation(t *testing.T) {
	m, _ := newManager(t,
		disabledRole("d8:project:secret-reader"),
		deprecatedAlias("d8:use:role:admin", "d8:namespace:admin"),
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "d8:project:admin"}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "view"}},
	)
	ctx := context.Background()

	reason := func(name string, enforce bool) string {
		r, err := m.roleViolation(ctx, name, enforce)
		require.NoError(t, err)
		return r
	}

	// the disabled annotation is a violation regardless of the binding kind
	assert.Contains(t, reason("d8:project:secret-reader", true), "disabled")
	assert.Contains(t, reason("d8:project:secret-reader", false), "disabled")

	// an allowed role without the annotation is fine
	assert.Empty(t, reason("d8:project:admin", true))

	// a role outside the allow-list is a violation only for project bindings
	assert.Contains(t, reason("view", true), "allowed project role list")
	assert.Empty(t, reason("view", false))

	// a missing role is not flagged here; existence is enforced by the binding webhook
	assert.Empty(t, reason("d8:project:ghost", false))

	// a deprecated alias keeps working through a native binding, but not through a project binding
	assert.Empty(t, reason("d8:use:role:admin", false))
	assert.Contains(t, reason("d8:use:role:admin", true), "allowed project role list")
}

// TestHandlePreCollectsNamespacesBeforeRender pins the reconcile ordering fix: Handle must refresh
// project.Status.Namespaces from the live cluster BEFORE rendering, so a schema-based template fans its
// namespaced objects into every project namespace on the same reconcile. The fake helm client records
// the namespace set it observed; it must include the additional namespace, not just the main one.
func TestHandlePreCollectsNamespacesBeforeRender(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, rbacv1.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, v1alpha2.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))

	tmpl := &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "tmpl"},
		Spec: v1alpha2.ProjectTemplateSpec{
			NetworkPolicy: &v1alpha2.NetworkPolicySpec{Mode: v1alpha2.LiteralParam(v1alpha2.NetworkPolicyModeIsolated)},
		},
	}
	project := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj"},
		Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "tmpl"},
	}
	label := map[string]string{v1alpha3.ResourceLabelProject: "proj"}
	mainNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", Labels: label}}
	extraNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj-extra", Labels: label}}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(tmpl, project, mainNS, extraNS).
		WithStatusSubresource(&v1alpha3.Project{}).
		Build()
	fh := &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true}}
	m := New(c, fh, logr.Discard())

	_, err := m.Handle(context.Background(), project)
	require.NoError(t, err)

	names := make([]string, 0, len(fh.seenNamespaces))
	for _, ns := range fh.seenNamespaces {
		names = append(names, ns.Name)
	}
	assert.ElementsMatch(t, []string{"proj", "proj-extra"}, names,
		"render must observe the additional namespace (status.namespaces pre-collected before render)")
}

// TestRoleViolationFailsClosed verifies that a transient API error while resolving a template role is
// propagated (fail closed) instead of being masked as "no violation".
func TestRoleViolationFailsClosed(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return apierrors.NewInternalError(errBoom)
		},
	}).Build()
	m := New(c, nil, logr.Discard())
	ctx := context.Background()

	_, err := m.roleViolation(ctx, "d8:project:admin", true)
	require.Error(t, err)

	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
	condErr := m.applyTemplateRolesCondition(ctx, project, []helm.BindingRoleRef{
		{BindingKind: v1alpha3.ProjectRoleBindingKind, BindingName: "b", RoleKind: "ClusterRole", RoleName: "d8:project:admin"},
	})
	require.Error(t, condErr)
	// the condition must NOT have been fabricated as allowed
	assert.Nil(t, conditionByType(project, v1alpha3.ProjectConditionTemplateRolesAllowed))
}

func TestApplyTemplateRolesCondition(t *testing.T) {
	m, _ := newManager(t,
		disabledRole("d8:project:secret-reader"),
		deprecatedAlias("d8:use:role:admin", "d8:namespace:admin"),
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "d8:project:admin"}},
	)
	ctx := context.Background()

	t.Run("disabled role flips the condition to false", func(t *testing.T) {
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
		require.NoError(t, m.applyTemplateRolesCondition(ctx, project, []helm.BindingRoleRef{
			{BindingKind: v1alpha3.ProjectRoleBindingKind, BindingName: "secret", RoleKind: "ClusterRole", RoleName: "d8:project:secret-reader"},
		}))
		assert.True(t, project.IsConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed))
		cond := conditionByType(project, v1alpha3.ProjectConditionTemplateRolesAllowed)
		assert.NotNil(t, cond)
		assert.Contains(t, cond.Message, "d8:project:secret-reader")
		assert.Contains(t, cond.Message, "disabled")
	})

	t.Run("allowed role keeps the condition true", func(t *testing.T) {
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
		require.NoError(t, m.applyTemplateRolesCondition(ctx, project, []helm.BindingRoleRef{
			{BindingKind: v1alpha3.ProjectRoleBindingKind, BindingName: "ok", RoleKind: "ClusterRole", RoleName: "d8:project:admin"},
		}))
		assert.False(t, project.IsConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed))
		cond := conditionByType(project, v1alpha3.ProjectConditionTemplateRolesAllowed)
		assert.NotNil(t, cond)
		assert.Empty(t, cond.Message)
	})

	t.Run("non-clusterrole ref is ignored", func(t *testing.T) {
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
		require.NoError(t, m.applyTemplateRolesCondition(ctx, project, []helm.BindingRoleRef{
			{BindingKind: "RoleBinding", BindingName: "rb", RoleKind: "Role", RoleName: "anything"},
		}))
		assert.False(t, project.IsConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed))
	})

	t.Run("native binding to a non-allow-list ClusterRole is allowed", func(t *testing.T) {
		// the allow-list is a PRB/CPRB policy; native RoleBindings may bind any existing role.
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
		require.NoError(t, m.applyTemplateRolesCondition(ctx, project, []helm.BindingRoleRef{
			{BindingKind: "ClusterRoleBinding", BindingName: "crb", RoleKind: "ClusterRole", RoleName: "cluster-admin"},
		}))
		assert.False(t, project.IsConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed))
	})

	t.Run("native binding to a deprecated alias keeps the project deployed", func(t *testing.T) {
		// a template written for an earlier release binds d8:use:role:admin with a plain RoleBinding;
		// user-authz keeps the alias for that, so the project must not turn Error
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
		require.NoError(t, m.applyTemplateRolesCondition(ctx, project, []helm.BindingRoleRef{
			{BindingKind: "RoleBinding", BindingName: "p-proj", RoleKind: "ClusterRole", RoleName: "d8:use:role:admin"},
		}))
		assert.False(t, project.IsConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed))
	})

	t.Run("offending bindings are listed deterministically", func(t *testing.T) {
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
		require.NoError(t, m.applyTemplateRolesCondition(ctx, project, []helm.BindingRoleRef{
			{BindingKind: v1alpha3.ProjectRoleBindingKind, BindingName: "b", RoleKind: "ClusterRole", RoleName: "d8:project:secret-reader"},
			{BindingKind: v1alpha3.ProjectRoleBindingKind, BindingName: "a", RoleKind: "ClusterRole", RoleName: "kube-system-admin"},
		}))
		assert.True(t, project.IsConditionFalse(v1alpha3.ProjectConditionTemplateRolesAllowed))
		cond := conditionByType(project, v1alpha3.ProjectConditionTemplateRolesAllowed)
		assert.NotNil(t, cond)
		// "a" (allow-list violation) sorts before "b" (disabled annotation)
		assert.Less(t, strings.Index(cond.Message, `"a"`), strings.Index(cond.Message, `"b"`))
	})
}

func TestEnsureTemplateName(t *testing.T) {
	t.Run("empty string becomes simple", func(t *testing.T) {
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj"}}
		m, c := newManager(t, project)
		require.NoError(t, m.ensureTemplateName(context.Background(), project))
		assert.Equal(t, MinimalTemplate, project.Spec.ProjectTemplateName)

		got := new(v1alpha3.Project)
		require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got))
		assert.Equal(t, MinimalTemplate, got.Spec.ProjectTemplateName)
	})

	t.Run("existing template is left alone", func(t *testing.T) {
		project := &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "proj"},
			Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "secure"},
		}
		m, c := newManager(t, project)
		before := new(v1alpha3.Project)
		require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, before))

		require.NoError(t, m.ensureTemplateName(context.Background(), project))
		assert.Equal(t, "secure", project.Spec.ProjectTemplateName)

		got := new(v1alpha3.Project)
		require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got))
		assert.Equal(t, before.ResourceVersion, got.ResourceVersion)
	})

	t.Run("virtual project is skipped", func(t *testing.T) {
		project := &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "deckhouse",
				Labels: map[string]string{v1alpha3.ProjectLabelVirtualProject: "true"},
			},
		}
		m, c := newManager(t, project)
		require.NoError(t, m.ensureTemplateName(context.Background(), project))
		assert.Empty(t, project.Spec.ProjectTemplateName)

		got := new(v1alpha3.Project)
		require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "deckhouse"}, got))
		assert.Empty(t, got.Spec.ProjectTemplateName)
	})

	t.Run("leftover wrap is not pinned to simple", func(t *testing.T) {
		project := &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "foo",
				Labels: map[string]string{v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace},
			},
		}
		m, c := newManager(t, project)
		require.NoError(t, m.ensureTemplateName(context.Background(), project))
		assert.Empty(t, project.Spec.ProjectTemplateName)

		got := new(v1alpha3.Project)
		require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
		assert.Empty(t, got.Spec.ProjectTemplateName)
		assert.Equal(t, v1alpha3.ManagedByNamespace, got.Labels[v1alpha3.ProjectLabelManagedByNamespace])
	})
}

func TestHandle_DeletesLeftoverWrapWhenNamespaceGone(t *testing.T) {
	leftover := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "foo",
			Labels: map[string]string{v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace},
		},
	}
	m, c := newManager(t, leftover)
	fh := &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true}}
	m.helmClient = fh

	_, err := m.Handle(context.Background(), leftover)
	require.NoError(t, err)
	assert.Zero(t, fh.analyzeCalls)

	got := new(v1alpha3.Project)
	err = c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got)
	require.True(t, apierrors.IsNotFound(err) || !got.DeletionTimestamp.IsZero())
}

func TestHandle_LeftoverWrapKeepsIdentityWhenHelmForeign(t *testing.T) {
	leftover := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "foo",
			Labels: map[string]string{v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace},
		},
	}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "foo",
		Annotations: map[string]string{
			helm.ResourceAnnotationReleaseName:      "foo",
			helm.ResourceAnnotationReleaseNamespace: "foo",
		},
	}}
	m, c := newManager(t, leftover, ns)
	fh := &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true}}
	m.helmClient = fh

	_, err := m.Handle(context.Background(), leftover)
	require.Error(t, err)
	assert.ErrorIs(t, err, helm.ErrForeignRelease)
	assert.Zero(t, fh.analyzeCalls)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Empty(t, got.Spec.ProjectTemplateName)
	assert.Equal(t, v1alpha3.ManagedByNamespace, got.Labels[v1alpha3.ProjectLabelManagedByNamespace])
	assert.Equal(t, v1alpha3.ProjectStateError, got.Status.State)
	assert.True(t, got.IsConditionFalse(v1alpha3.ProjectConditionHelmOwnership))

	updated := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, updated))
	assert.Equal(t, "foo", updated.Annotations[helm.ResourceAnnotationReleaseName])
	assert.Equal(t, "foo", updated.Annotations[helm.ResourceAnnotationReleaseNamespace])
}

func TestHandle_RequeuesLeftoverWrapWhenNamespaceGetFails(t *testing.T) {
	leftover := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "foo",
			Labels: map[string]string{v1alpha3.ProjectLabelManagedByNamespace: v1alpha3.ManagedByNamespace},
		},
	}
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(leftover).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Namespace); ok {
				return errors.New("namespace get failed")
			}
			return c.Get(ctx, key, obj, opts...)
		},
	}).Build()
	m := New(c, &fakeHelmClient{}, logr.Discard())

	_, err := m.Handle(context.Background(), leftover.DeepCopy())
	require.Error(t, err)

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "foo"}, got))
	assert.Empty(t, got.Spec.ProjectTemplateName)
	assert.Equal(t, v1alpha3.ManagedByNamespace, got.Labels[v1alpha3.ProjectLabelManagedByNamespace])
}

// Deleting a project issues the Helm uninstall and then has to wait for the namespace to actually
// disappear before the finalizer goes: the uninstall does not wait, and "kubectl delete project"
// must block for as long as "kubectl delete ns" used to.
// A namespace that Kubernetes finalized -- nothing left in spec.finalizers or metadata.finalizers -- and
// that is still there was not removed by the last step of its deletion. A delete of such a namespace
// removes it, so the project sends one, on the UID it read; a namespace that still has a finalizer is
// left to the namespace controller.
func TestDelete_DeletesAgainANamespaceFinalizedButStillThere(t *testing.T) {
	now := metav1.Now()
	finalized := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj", DeletionTimestamp: &now,
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}}}
	stillFinalizing := finalized.DeepCopy()
	stillFinalizing.Spec.Finalizers = []corev1.FinalizerName{corev1.FinalizerKubernetes}

	tests := []struct {
		name     string
		read     *corev1.Namespace
		expected []string
	}{
		{name: "finalized but still there", read: finalized, expected: []string{"proj uid-proj"}},
		{name: "still finalizing", read: stillFinalizing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "proj-uid",
				Finalizers: []string{v1alpha3.ProjectFinalizer}, DeletionTimestamp: &now}}
			// the fake keeps a deleting object only while it has a finalizer
			held := tt.read.DeepCopy()
			held.Finalizers = []string{"test.example/hold"}
			var deleted []string
			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
				require.NoError(t, add(scheme))
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(project, held).WithStatusSubresource(&v1alpha3.Project{}).
				WithInterceptorFuncs(interceptor.Funcs{Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					if _, ok := obj.(*corev1.Namespace); ok {
						options := new(client.DeleteOptions)
						options.ApplyOptions(opts)
						uid := ""
						if options.Preconditions != nil && options.Preconditions.UID != nil {
							uid = string(*options.Preconditions.UID)
						}
						deleted = append(deleted, obj.GetName()+" "+uid)
						return nil
					}
					return cl.Delete(ctx, obj, opts...)
				}}).Build()
			m := New(c, &fakeHelmClient{}, logr.Discard(), WithAPIReader(staticReader{Reader: c, namespace: tt.read}))

			res, err := m.Delete(context.Background(), project)
			require.NoError(t, err)
			assert.Positive(t, res.RequeueAfter, "the project waits for the namespace to go")
			assert.Equal(t, tt.expected, deleted)
		})
	}
}

// The deletion of a project issues its deletes once -- the administrators binding, the uninstall of the
// release, the namespace -- and then only waits for the namespace to go: a poll while the namespace is
// terminating sends none of them again.
func TestDelete_WaitsForTheNamespaceWithoutDeletingAgain(t *testing.T) {
	now := metav1.Now()
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "proj-uid",
		Finalizers: []string{v1alpha3.ProjectFinalizer}, DeletionTimestamp: &now}}
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj",
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}, Finalizers: []string{"kubernetes"}, DeletionTimestamp: &now}}
	binding := &v1alpha3.ProjectRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: v1alpha3.ProjectAdministratorsBinding, Namespace: "proj"}}
	var deletes []string
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(project, namespace, binding).WithStatusSubresource(&v1alpha3.Project{}).
		WithInterceptorFuncs(interceptor.Funcs{Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			deletes = append(deletes, fmt.Sprintf("%T %s", obj, obj.GetName()))
			return cl.Delete(ctx, obj, opts...)
		}}).Build()
	fh := &fakeHelmClient{}
	m := New(c, fh, logr.Discard())

	_, err := m.Delete(context.Background(), storedProject(t, c))
	require.NoError(t, err)
	require.Contains(t, deletes, "*v1alpha3.ProjectRoleBinding d8-administrators")
	require.Equal(t, 1, fh.deleteCalls)

	deletes = nil
	res, err := m.Delete(context.Background(), storedProject(t, c))
	require.NoError(t, err)
	assert.Positive(t, res.RequeueAfter, "the project still waits for its namespace")
	assert.Empty(t, deletes, "a poll deletes nothing again")
	assert.Equal(t, 1, fh.deleteCalls, "a poll does not uninstall the release again")
}

func TestDelete_KeepsFinalizerWhileNamespaceExists(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	now := metav1.Now()
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name:              "proj",
		Finalizers:        []string{v1alpha3.ProjectFinalizer},
		DeletionTimestamp: &now,
	}}
	// A namespace that is still on its way out: the uninstall has been issued, Kubernetes is still
	// purging its contents.
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:              "proj",
		Finalizers:        []string{"kubernetes"},
		DeletionTimestamp: &now,
	}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(project, namespace).WithStatusSubresource(&v1alpha3.Project{}).Build()
	helmClient := &fakeHelmClient{}
	m := New(c, helmClient, logr.Discard())

	res, err := m.Delete(context.Background(), project)
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if res.RequeueAfter < namespaceDeletionPoll || res.RequeueAfter > namespaceDeletionPollMax {
		t.Fatalf("expected a bounded requeue while the namespace exists, got %+v", res)
	}
	got := new(v1alpha3.Project)
	if err := c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got); err != nil {
		t.Fatalf("the project must still exist while its namespace does: %v", err)
	}
	if !controllerutil.ContainsFinalizer(got, v1alpha3.ProjectFinalizer) {
		t.Fatal("the finalizer must stay while the namespace exists")
	}
	if !got.IsConditionFalse(v1alpha3.ProjectConditionNamespaceDeleted) {
		t.Fatalf("the project must say it waits for its namespace, conditions: %+v", got.Status.Conditions)
	}
	// The same situation on the next poll must not produce a new revision: a namespace stuck for
	// good would otherwise cost an etcd write per poll.
	if _, err := m.Delete(context.Background(), got); err != nil {
		t.Fatalf("second Delete: %v", err)
	}
	again := new(v1alpha3.Project)
	if err := c.Get(context.Background(), client.ObjectKey{Name: "proj"}, again); err != nil {
		t.Fatal(err)
	}
	if again.ResourceVersion != got.ResourceVersion {
		t.Fatalf("an unchanged deletion wait must not write the status again: rv %s -> %s", got.ResourceVersion, again.ResourceVersion)
	}

	// The namespace is gone -- Kubernetes drops it once its own finalizers are cleared. The fake
	// client keeps a deleting object around while it has finalizers, exactly like the real API
	// server, so releasing them is what makes it disappear.
	if err := c.Get(context.Background(), client.ObjectKey{Name: "proj"}, namespace); err != nil {
		t.Fatal(err)
	}
	namespace.Finalizers = nil
	if err := c.Update(context.Background(), namespace); err != nil {
		t.Fatal(err)
	}
	res, err = m.Delete(context.Background(), got)
	if err != nil {
		t.Fatalf("Delete after the namespace is gone: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("no requeue expected once the namespace is gone, got %+v", res)
	}
	err = c.Get(context.Background(), client.ObjectKey{Name: "proj"}, new(v1alpha3.Project))
	if !apierrors.IsNotFound(err) {
		t.Fatalf("the project must be gone once its finalizer is removed, got %v", err)
	}
}

// deletingProjectWith builds a manager over a project that is being deleted and the given namespace.
func deletingProjectWith(t *testing.T, namespace *corev1.Namespace) (*Manager, client.Client, *v1alpha3.Project) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	deletedAt := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name:              "proj",
		Finalizers:        []string{v1alpha3.ProjectFinalizer},
		DeletionTimestamp: &deletedAt,
	}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(project, namespace).WithStatusSubresource(&v1alpha3.Project{}).Build()
	return New(c, &fakeHelmClient{}, logr.Discard()), c, project
}

// The namespace of the project is gone, and a namespace of the same name was created before the
// finalizer went: CI and GitOps tools delete and create a namespace in a loop. The new namespace is
// not the project's, so the project must not wait for it: it would wait forever, as nothing deletes
// that namespace, and nothing can remove the finalizer of the project either.
func TestDelete_LetsGoOfANamespaceCreatedAfterTheProjectWasDeleted(t *testing.T) {
	recreated := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "proj",
		UID:  "new-namespace",
		// What the namespace controller has stamped on it while the project was still there.
		Labels: map[string]string{helm.ResourceLabelManagedBy: helm.ManagedByHelm},
		Annotations: map[string]string{
			helm.ResourceAnnotationReleaseName:      "proj",
			helm.ResourceAnnotationReleaseNamespace: "",
		},
	}}
	m, c, project := deletingProjectWith(t, recreated)

	res, err := m.Delete(context.Background(), project)
	require.NoError(t, err)
	assert.Zero(t, res.RequeueAfter, "the project must not wait for a namespace that is not its own")

	err = c.Get(context.Background(), client.ObjectKey{Name: "proj"}, new(v1alpha3.Project))
	assert.True(t, apierrors.IsNotFound(err), "the finalizer must go, got %v", err)

	got := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got), "the new namespace must be left alone")
	assert.True(t, got.DeletionTimestamp.IsZero(), "the new namespace must not be deleted")
	assert.Equal(t, 1, m.helmClient.(*fakeHelmClient).forgotMainNamespaceObjects,
		"the uninstall must not delete objects of the same names in the new namespace")
}

// The project deletes its namespace on the UID it read: a namespace created under the name between the
// read and the delete is a different object, and the API server refuses to delete it on that UID.
func TestDelete_DeletesItsNamespaceOnTheUIDItRead(t *testing.T) {
	own := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "own-namespace",
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}, Finalizers: []string{"kubernetes"}}}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	deletedAt := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", Finalizers: []string{v1alpha3.ProjectFinalizer}, DeletionTimestamp: &deletedAt}}
	var preconditions []*metav1.Preconditions
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(project, own).WithStatusSubresource(&v1alpha3.Project{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				if _, ok := obj.(*corev1.Namespace); ok {
					options := new(client.DeleteOptions)
					options.ApplyOptions(opts)
					preconditions = append(preconditions, options.Preconditions)
				}
				return cl.Delete(ctx, obj, opts...)
			},
		}).Build()
	m := New(c, &fakeHelmClient{}, logr.Discard())

	_, err := m.Delete(context.Background(), project)
	require.NoError(t, err)
	require.Len(t, preconditions, 1, "the namespace is deleted once")
	require.NotNil(t, preconditions[0])
	require.NotNil(t, preconditions[0].UID)
	assert.Equal(t, types.UID("own-namespace"), *preconditions[0].UID)
}

// The uninstall deletes the objects of the release in the namespace of the project only while that
// namespace is the project's; a namespace that is gone takes them with it.
func TestDelete_ForgetsTheObjectsOfTheMainNamespaceOnlyWhenItIsLost(t *testing.T) {
	own := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "own",
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj"}, Finalizers: []string{"kubernetes"}}}
	m, _, project := deletingProjectWith(t, own)
	_, err := m.Delete(context.Background(), project)
	require.NoError(t, err)
	assert.Zero(t, m.helmClient.(*fakeHelmClient).forgotMainNamespaceObjects, "the uninstall deletes the objects of the namespace of the project")

	other := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "other"}}
	m, _, project = deletingProjectWith(t, other)
	_, err = m.Delete(context.Background(), project)
	require.NoError(t, err)
	assert.Equal(t, 1, m.helmClient.(*fakeHelmClient).forgotMainNamespaceObjects, "a namespace that is gone holds none of them")
}

// The namespace of the project is still there and is not being deleted: the uninstall did not reach
// it, or the release was gone already. The project deletes its namespace itself instead of waiting
// for an uninstall that will never delete it.
func TestDelete_DeletesItsOwnNamespaceTheUninstallMissed(t *testing.T) {
	own := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   "proj",
		UID:    "own-namespace",
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj", v1alpha3.ResourceLabelHeritage: v1alpha3.ResourceHeritageMultitenancy},
	}}
	m, c, project := deletingProjectWith(t, own)

	_, err := m.Delete(context.Background(), project)
	require.NoError(t, err)

	got := new(corev1.Namespace)
	err = c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got)
	if err == nil {
		assert.False(t, got.DeletionTimestamp.IsZero(), "the project must delete its own namespace")
		return
	}
	assert.True(t, apierrors.IsNotFound(err), "the project must delete its own namespace, got %v", err)
}

// The informer cache can lag behind: right after the uninstall it may not have the namespace yet, or
// have an older copy. The project decides whether its namespace is there, and whether it is its own,
// on what the API server says: deciding on the cache would drop the finalizer and leave behind a
// namespace that carries the project label and that nobody but the controller may delete.
func TestDelete_DecidesOnTheNamespaceTheAPIServerHas(t *testing.T) {
	own := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   "proj",
		UID:    "own-namespace",
		Labels: map[string]string{v1alpha3.ResourceLabelProject: "proj", v1alpha3.ResourceLabelHeritage: v1alpha3.ResourceHeritageMultitenancy},
	}}
	_, server, project := deletingProjectWith(t, own)
	lagging := interceptor.NewClient(server.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*corev1.Namespace); ok {
				return apierrors.NewNotFound(corev1.Resource("namespaces"), key.Name)
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	m := New(lagging, &fakeHelmClient{}, logr.Discard(), WithAPIReader(server))

	_, err := m.Delete(context.Background(), project)
	require.NoError(t, err)

	got := new(corev1.Namespace)
	err = server.Get(context.Background(), client.ObjectKey{Name: "proj"}, got)
	if err == nil {
		assert.False(t, got.DeletionTimestamp.IsZero(), "the project must delete its own namespace the cache does not show yet")
		require.NoError(t, server.Get(context.Background(), client.ObjectKey{Name: "proj"}, new(v1alpha3.Project)),
			"the project must wait for its namespace")
		return
	}
	assert.True(t, apierrors.IsNotFound(err), "the project must delete its own namespace the cache does not show yet, got %v", err)
}

// requireNamespaceDeleted asserts that the deletion of the project deleted its namespace.
func requireNamespaceDeleted(t *testing.T, c client.Client) {
	t.Helper()
	got := new(corev1.Namespace)
	err := c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got)
	if err == nil {
		assert.False(t, got.DeletionTimestamp.IsZero(), "the project must delete its own namespace")
		return
	}
	assert.True(t, apierrors.IsNotFound(err), "the project must delete its own namespace, got %v", err)
}

// requireNamespaceLeft asserts that the deletion of the project left its namespace and let the project
// go.
func requireNamespaceLeft(t *testing.T, c client.Client) {
	t.Helper()
	got := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got))
	assert.True(t, got.DeletionTimestamp.IsZero(), "the kept namespace must not be deleted")
	err := c.Get(context.Background(), client.ObjectKey{Name: "proj"}, new(v1alpha3.Project))
	assert.True(t, apierrors.IsNotFound(err), "the finalizer must go, got %v", err)
}

func ownNamespace(labels, annotations map[string]string) *corev1.Namespace {
	all := map[string]string{v1alpha3.ResourceLabelProject: "proj"}
	for k, v := range labels {
		all[k] = v
	}
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "own-namespace", Labels: all, Annotations: annotations}}
}

// A template may mark the main namespace unmanaged, or give it the helm.sh/resource-policy: keep
// annotation: the release used to leave such a namespace in place, and so does the deletion of the
// project, without waiting for it. The template decides, through what it renders.
func TestDelete_LeavesTheNamespaceTheTemplateKeeps(t *testing.T) {
	for name, rendered := range map[string]string{
		"unmanaged": "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n  labels:\n    projects.deckhouse.io/unmanaged: \"true\"\n",
		"keep":      "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n  annotations:\n    helm.sh/resource-policy: keep\n",
	} {
		t.Run(name, func(t *testing.T) {
			m, c, project := deletingProjectWith(t, ownNamespace(nil, nil))
			require.NoError(t, c.Create(context.Background(), &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "helm"},
				Spec: v1alpha2.ProjectTemplateSpec{ResourcesTemplate: rendered}}))
			project.Spec.ProjectTemplateName = "helm"
			fh := &fakeHelmClient{renderedTemplate: rendered}
			m.helmClient = fh

			res, err := m.Delete(context.Background(), project)
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter)
			requireNamespaceLeft(t, c)
			// a namespace the template keeps loses the objects of the release, as Helm does
			assert.Zero(t, fh.forgotMainNamespaceObjects)
			assert.Nil(t, fh.keptNamespaceObjects)
			assertOrphaned(t, c, v1alpha3.OrphanedKept)
		})
	}
}

// assertOrphaned asserts the orphaned label of the namespace of the project, "" for none.
func assertOrphaned(t *testing.T, c client.Client, want string) {
	t.Helper()
	ns := new(corev1.Namespace)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, ns))
	assert.Equal(t, want, ns.Labels[v1alpha3.NamespaceLabelOrphaned])
}

// The unmanaged label and the keep annotation on the live namespace do not keep it: anybody who may
// update the namespace could put them there, and would stop the deletion of the namespace with its
// project. Only the template keeps the namespace.
func TestDelete_TheMarksOnTheLiveNamespaceDoNotKeepIt(t *testing.T) {
	marked := ownNamespace(map[string]string{v1alpha3.ResourceLabelUnmanaged: "true"}, map[string]string{"helm.sh/resource-policy": "keep"})
	m, c, project := deletingProjectWith(t, marked)
	require.NoError(t, c.Create(context.Background(), &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "helm"},
		Spec: v1alpha2.ProjectTemplateSpec{ResourcesTemplate: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n"}}))
	project.Spec.ProjectTemplateName = "helm"
	m.helmClient = &fakeHelmClient{renderedTemplate: "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n"}

	_, err := m.Delete(context.Background(), project)
	require.NoError(t, err)
	requireNamespaceDeleted(t, c)
}

// A template that is gone or does not render cannot say whether it keeps the namespace. The namespace
// stays, as losing it cannot be undone, the project gets an event that says why, and the project goes.
func TestDelete_LeavesTheNamespaceWhenTheTemplateCannotSay(t *testing.T) {
	tests := []struct {
		name     string
		template *v1alpha2.ProjectTemplate
		fh       *fakeHelmClient
		reason   string
	}{
		{name: "the template is gone", fh: &fakeHelmClient{}, reason: "the 'helm' project template is gone"},
		{name: "the template does not render",
			template: &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "helm"},
				Spec: v1alpha2.ProjectTemplateSpec{ResourcesTemplate: "{{ fail }}"}},
			fh:     &fakeHelmClient{renderTemplateErr: errors.New("parse error")},
			reason: "the 'helm' project template does not render: parse error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, c, project := deletingProjectWith(t, ownNamespace(nil, nil))
			for name, owner := range map[string]string{"proj-db": "proj", "proj-logs": "proj", "proj-old": "another", "project-team": "proj-next", "proj-unclaimed": ""} {
				ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name), Labels: map[string]string{v1alpha3.ResourceLabelProject: owner}}}
				require.NoError(t, c.Create(context.Background(), ns))
			}
			// Membership changed since the last Project status update.
			project.Status.Namespaces = []v1alpha3.NamespaceStatus{{Name: "proj-old", Kind: v1alpha3.NamespaceKindAdditional}}
			if tt.template != nil {
				require.NoError(t, c.Create(context.Background(), tt.template))
			}
			project.Spec.ProjectTemplateName = "helm"
			m.helmClient = tt.fh
			recorder := record.NewFakeRecorder(10)
			m.recorder = recorder

			res, err := m.Delete(context.Background(), project)
			require.NoError(t, err)
			assert.Zero(t, res.RequeueAfter)
			requireNamespaceLeft(t, c)
			require.Len(t, recorder.Events, 1)
			event := <-recorder.Events
			assert.Contains(t, event, "Warning NamespaceKept")
			assert.Contains(t, event, tt.reason)
			// the uninstall leaves the objects of the release in the namespace, so the namespace keeps
			// the isolation and the quota of the project
			assert.Equal(t, map[string]struct{}{"proj": {}, "proj-db": {}, "proj-logs": {}}, tt.fh.keptNamespaceObjects)
			require.True(t, apierrors.IsNotFound(c.Get(context.Background(), client.ObjectKeyFromObject(project), new(v1alpha3.Project))), "deletion must complete")
			assert.Contains(t, event, "projects.deckhouse.io/orphaned=kept", "the event says how to remove the namespaces")
			assertOrphaned(t, c, v1alpha3.OrphanedKept)
		})
	}
}

// The keep annotation alone does not keep the namespace from the deletion of its project: the
// controller puts it on the namespace of every project so that no upgrade of a release deletes the
// namespace, and the project deletes its namespace itself. Only the unmanaged label of the template
// keeps it.
func TestDelete_DeletesItsOwnNamespaceDespiteTheKeepAnnotation(t *testing.T) {
	own := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:        "proj",
		UID:         "own-namespace",
		Labels:      map[string]string{v1alpha3.ResourceLabelProject: "proj", v1alpha3.ResourceLabelHeritage: v1alpha3.ResourceHeritageMultitenancy},
		Annotations: map[string]string{"helm.sh/resource-policy": "keep"},
	}}
	m, c, project := deletingProjectWith(t, own)

	_, err := m.Delete(context.Background(), project)
	require.NoError(t, err)

	got := new(corev1.Namespace)
	err = c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got)
	if err == nil {
		assert.False(t, got.DeletionTimestamp.IsZero(), "the project must delete its own namespace")
		return
	}
	assert.True(t, apierrors.IsNotFound(err), "the project must delete its own namespace, got %v", err)
}

// The poll starts fast and slows down with the time the namespace has spent terminating, so a
// namespace that never finishes costs a reconcile a minute rather than twenty.
func TestNamespaceDeletionPollGrows(t *testing.T) {
	for _, tc := range []struct {
		terminatingFor time.Duration
		want           time.Duration
	}{
		{0, namespaceDeletionPoll},
		{10 * time.Second, namespaceDeletionPoll},
		{40 * time.Second, 10 * time.Second},
		{10 * time.Minute, namespaceDeletionPollMax},
	} {
		if got := namespaceDeletionPollFor(tc.terminatingFor); got != tc.want {
			t.Errorf("terminating for %s: got %s, want %s", tc.terminatingFor, got, tc.want)
		}
	}
}

// TestPrepareProjectStampsTheProjectLabel: the Project carries its own name in
// projects.deckhouse.io/project, so a ClusterResourceGrantPolicy can select a project by name through
// projectSelector, the same key every namespace of the project carries.
func TestPrepareProjectStampsTheProjectLabel(t *testing.T) {
	project := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj", Labels: map[string]string{v1alpha3.ResourceLabelProject: "someone-else"}},
		Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "secure"},
	}
	m, c := newManager(t, project)
	require.NoError(t, m.prepareProject(context.Background(), project))

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "proj"}, got))
	assert.Equal(t, "proj", got.Labels[v1alpha3.ResourceLabelProject])
	assert.Equal(t, "secure", got.Labels[v1alpha3.ResourceLabelTemplate])
}

// TestEnsureVirtualProjectsStampsTheProjectLabel: the virtual projects carry their own name in
// projects.deckhouse.io/project like every other Project, including one created before the label
// existed.
func TestEnsureVirtualProjectsStampsTheProjectLabel(t *testing.T) {
	existing := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: DefaultProjectName, Labels: map[string]string{
			v1alpha3.ResourceLabelHeritage:      v1alpha3.ResourceHeritageDeckhouse,
			v1alpha3.ProjectLabelVirtualProject: "true",
		}},
		Spec: v1alpha3.ProjectSpec{ProjectTemplateName: VirtualTemplate},
	}
	m, c := newManager(t, existing)
	require.NoError(t, m.ensureVirtualProjects(context.Background()))

	for _, name := range []string{DeckhouseProjectName, DefaultProjectName} {
		got := new(v1alpha3.Project)
		require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: name}, got))
		assert.Equal(t, name, got.Labels[v1alpha3.ResourceLabelProject], name)
		assert.Equal(t, "true", got.Labels[v1alpha3.ProjectLabelVirtualProject], name)
	}
}

// TestPrepareProjectMirrorsTheNamespaceOwners: a Project adopted before its owners were copied gets the
// owners of its main namespace on the next reconcile, and a Project whose namespace has none -- one a
// user created -- keeps its ownerReferences as they are.
func TestPrepareProjectMirrorsTheNamespaceOwners(t *testing.T) {
	tenant := metav1.OwnerReference{APIVersion: "example.com/v1", Kind: "Tenant", Name: "team", UID: "uid-tenant"}
	own := metav1.OwnerReference{APIVersion: "example.com/v1", Kind: "Release", Name: "gitops", UID: "uid-own"}

	adopted := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "adopted"}, Spec: v1alpha3.ProjectSpec{ProjectTemplateName: "simple"}}
	adoptedNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "adopted", OwnerReferences: []metav1.OwnerReference{tenant}}}
	created := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "created", OwnerReferences: []metav1.OwnerReference{own}},
		Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "simple"},
	}
	createdNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "created"}}
	m, c := newManager(t, adopted, adoptedNamespace, created, createdNamespace)

	require.NoError(t, m.prepareProject(context.Background(), adopted))
	require.NoError(t, m.prepareProject(context.Background(), created))

	got := new(v1alpha3.Project)
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "adopted"}, got))
	assert.Equal(t, []metav1.OwnerReference{tenant}, got.OwnerReferences)
	assert.Equal(t, "uid-tenant", got.Annotations[v1alpha3.ProjectAnnotationNamespaceOwners])

	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Name: "created"}, got))
	assert.Equal(t, []metav1.OwnerReference{own}, got.OwnerReferences, "a user-created Project is left as it is")
	assert.NotContains(t, got.Annotations, v1alpha3.ProjectAnnotationNamespaceOwners)
}

// TestUpgradeResourcesSkipsADeletingProject: a Project that is being deleted -- by the garbage collector
// together with its namespace -- is not upgraded, so that neither a reapply nor an upgrade with a changed
// release hash creates its namespace again.
func TestUpgradeResourcesSkipsADeletingProject(t *testing.T) {
	ctx := context.Background()
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "proj", DeletionTimestamp: ptr.To(metav1.Now())}}
	m, _ := newManager(t)
	fh := &fakeHelmClient{}
	m.helmClient = fh

	_, err := m.upgradeResources(ctx, project, structuredTemplate())
	require.NoError(t, err)
	assert.Zero(t, fh.upgradeCalls, "a Project that is being deleted is not upgraded")
	assert.Zero(t, fh.analyzeCalls, "nor are its manifests analyzed")
}

type keptMembershipReader struct {
	client.Reader
	err error
}

func (r keptMembershipReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return r.err
}

type uninstallGuard struct {
	*fakeHelmClient
	calls int
}

func (h *uninstallGuard) Delete(context.Context, string) error { h.calls++; return nil }

func TestDelete_WaitsForAuthoritativeMembershipBeforeUninstall(t *testing.T) {
	ctx := context.Background()
	m, c, p := deletingProjectWith(t, ownNamespace(nil, nil))
	p.Spec.ProjectTemplateName = "missing"
	h := &uninstallGuard{fakeHelmClient: &fakeHelmClient{}}
	m.helmClient = h
	unavailable := apierrors.NewServiceUnavailable("namespace list unavailable")
	m.apiReader = keptMembershipReader{Reader: c, err: unavailable}
	_, err := m.Delete(ctx, p)
	require.ErrorIs(t, err, unavailable)
	require.Zero(t, h.calls)
	require.Nil(t, h.keptNamespaceObjects)
	var live v1alpha3.Project
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(p), &live))
	require.Contains(t, live.Finalizers, v1alpha3.ProjectFinalizer)
	m.apiReader = c
	_, err = m.Delete(ctx, &live)
	require.NoError(t, err)
	require.Equal(t, 1, h.calls)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(p), &live)))
}

// A pass that finds the project as the pass before left it, the case of every project after a start of the
// controller, writes nothing: not the status, whose conditions are set again at the current time, not the
// project, not the main namespace that stays out of the release, and it deletes no administrators binding
// that is not there. The stored conditions keep their times.
// A project an earlier version installed, with its namespace in its release and stamped, is taken out
// of its release by its first reconcile after the update and ends Deployed; the reconcile after that
// writes nothing, as for any settled project.
func TestHandle_TakesAProjectOfAnEarlierVersionOutOfItsReleaseAndSettles(t *testing.T) {
	ctx := context.Background()
	project := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj"},
		Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "tmpl"},
	}
	namespace := stampedNamespace(nil)
	namespace.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
	outcome := helm.ReleaseOutcome{Namespace: settledNamespace()}

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	counted := new(writes)
	c := ownershipFixture(scheme).WithObjects(structuredTemplate(), project, namespace).
		WithStatusSubresource(&v1alpha3.Project{}).
		WithInterceptorFuncs(counted.funcs(namespaceApplies(nil, ""))).Build()
	fh := &fakeHelmClient{earlierVersion: true, namespaceInRelease: true, applyResult: outcome, analyzeResult: outcome}
	m := New(c, fh, logr.Discard())

	_, err := m.Handle(ctx, storedProject(t, c))
	require.NoError(t, err)
	migrated := storedProject(t, c)
	require.Equal(t, v1alpha3.ProjectStateDeployed, migrated.Status.State, "conditions: %+v", migrated.Status.Conditions)
	assert.True(t, migrated.NamespaceOutsideRelease())
	assert.Equal(t, 1, fh.forgotNamespace)
	live := new(corev1.Namespace)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, live))
	assert.Equal(t, types.UID("uid-proj"), live.UID)
	assert.Equal(t, "true", live.Labels[v1alpha3.NamespaceLabelOutsideRelease])
	assert.Equal(t, helm.ResourcePolicyKeep, live.Annotations[helm.ResourcePolicy])
	assert.False(t, helm.HasOwnReleaseStamp(live, "proj"))

	// the conditions as the pass left them, an hour ago
	hourAgo := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
	for i := range migrated.Status.Conditions {
		migrated.Status.Conditions[i].LastTransitionTime = hourAgo
		migrated.Status.Conditions[i].LastProbeTime = hourAgo
	}
	require.NoError(t, c.Status().Update(ctx, migrated))

	counted.counting = true
	_, err = m.Handle(ctx, storedProject(t, c))
	require.NoError(t, err)
	assert.Empty(t, counted.made, "the next pass writes nothing")
	assert.Equal(t, 1, fh.forgotNamespace, "the release is not read for the namespace again")
}

// settledNamespace is the main namespace of the proj project as the post-renderer hands it out once the
// release does not hold it.
func settledNamespace() *unstructured.Unstructured {
	rendered := renderedAdoptedNamespace()
	rendered.SetLabels(map[string]string{v1alpha3.ResourceLabelProject: "proj", v1alpha3.NamespaceLabelOutsideRelease: "true"})
	rendered.SetAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})
	return rendered
}

func TestHandle_WritesNothingOnASettledProject(t *testing.T) {
	ctx := context.Background()
	project := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "proj"},
		Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "tmpl"},
	}
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:              "proj",
		UID:               "uid-proj",
		CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour)),
		Labels:            map[string]string{v1alpha3.ResourceLabelProject: "proj"},
	}}
	project.Annotations = map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"}
	outcome := helm.ReleaseOutcome{Namespace: settledNamespace()}

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, rbacv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	counted := new(writes)
	c := ownershipFixture(scheme).WithObjects(structuredTemplate(), project, namespace).
		WithStatusSubresource(&v1alpha3.Project{}).
		WithInterceptorFuncs(counted.funcs(namespaceApplies(nil, ""))).Build()
	m := New(c, &fakeHelmClient{applyResult: outcome, analyzeResult: outcome}, logr.Discard())

	_, err := m.Handle(ctx, storedProject(t, c))
	require.NoError(t, err)
	settled := storedProject(t, c)
	require.Equal(t, v1alpha3.ProjectStateDeployed, settled.Status.State, "conditions: %+v", settled.Status.Conditions)

	// the conditions as an earlier pass left them, an hour ago
	hourAgo := metav1.NewTime(time.Now().Add(-time.Hour).Truncate(time.Second))
	for i := range settled.Status.Conditions {
		settled.Status.Conditions[i].LastTransitionTime = hourAgo
		settled.Status.Conditions[i].LastProbeTime = hourAgo
	}
	require.NoError(t, c.Status().Update(ctx, settled))
	before := storedProject(t, c)

	counted.counting = true
	_, err = m.Handle(ctx, storedProject(t, c))
	require.NoError(t, err)

	assert.Empty(t, counted.made, "the second pass writes nothing")
	after := storedProject(t, c)
	assert.Equal(t, before.ResourceVersion, after.ResourceVersion)
	for _, cond := range after.Status.Conditions {
		assert.True(t, cond.LastTransitionTime.Equal(&hourAgo), "%s keeps its lastTransitionTime", cond.Type)
		assert.True(t, cond.LastProbeTime.Equal(&hourAgo), "%s keeps its lastProbeTime", cond.Type)
	}
}

// The apply of the main namespace of a project that stays out of its release is not sent when the namespace
// is what it would make it: the namespace has the labels and annotations of the render, and the apply
// entry of the field manager owns exactly them. Any other namespace gets the apply.
func TestApplyMainNamespace_SkipsAnApplyThatChangesNothing(t *testing.T) {
	rendered := func() *unstructured.Unstructured {
		namespace := renderedAdoptedNamespace()
		namespace.SetLabels(map[string]string{v1alpha3.ResourceLabelProject: "proj", v1alpha3.NamespaceLabelOutsideRelease: "true"})
		namespace.SetAnnotations(map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})
		return namespace
	}
	labels := map[string]string{v1alpha3.ResourceLabelProject: "proj", v1alpha3.NamespaceLabelOutsideRelease: "true", "team": "a"}
	annotations := map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep}
	owned := applyEntry(mainNamespaceFieldOwner, rendered().GetLabels(), nil)
	keep := applyEntry(keepFieldOwner, nil, map[string]string{helm.ResourcePolicy: helm.ResourcePolicyKeep})

	tests := []struct {
		name        string
		labels      map[string]string
		annotations map[string]string
		entries     []metav1.ManagedFieldsEntry
		uid         types.UID
		applied     bool
	}{
		{name: "the namespace as the apply makes it", entries: []metav1.ManagedFieldsEntry{owned}},
		{
			name:    "a label of the render has another value",
			labels:  map[string]string{v1alpha3.ResourceLabelProject: "other", v1alpha3.NamespaceLabelOutsideRelease: "true"},
			entries: []metav1.ManagedFieldsEntry{owned},
			applied: true,
		},
		{
			// the apply of keep, under its own field manager, puts the missing keep back first
			name:        "keep is missing",
			annotations: map[string]string{},
			entries:     []metav1.ManagedFieldsEntry{owned},
		},
		{
			name:    "the apply owns a label the render no longer has",
			entries: []metav1.ManagedFieldsEntry{applyEntry(mainNamespaceFieldOwner, labels, annotations)},
			applied: true,
		},
		{
			name:    "another field manager owns the labels",
			entries: []metav1.ManagedFieldsEntry{applyEntry("helm", rendered().GetLabels(), rendered().GetAnnotations())},
			applied: true,
		},
		{
			name: "the entry of the field manager is of an update",
			entries: func() []metav1.ManagedFieldsEntry {
				entry := owned
				entry.Operation = metav1.ManagedFieldsOperationUpdate
				return []metav1.ManagedFieldsEntry{entry}
			}(),
			applied: true,
		},
		{name: "no managedFields", applied: true},
		// the apply of keep, which goes first, is refused, and nothing more is sent
		{name: "a namespace of another UID", entries: []metav1.ManagedFieldsEntry{owned}, uid: "uid-other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.labels == nil {
				tt.labels = labels
			}
			if tt.annotations == nil {
				tt.annotations = annotations
			}
			if tt.uid == "" {
				tt.uid = "uid-proj"
			}
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: tt.uid, Labels: tt.labels, Annotations: tt.annotations,
				ManagedFields: append(slices.Clone(tt.entries), keep)}}
			m, _, applies := adoptedProjectManager(t, "", ns)

			_ = m.applyMainNamespace(context.Background(), adoptedProject("uid-proj"), helm.ReleaseOutcome{Namespace: rendered()}, "uid-proj", false)

			main := appliesOf(*applies, mainNamespaceFieldOwner)
			if tt.applied {
				assert.Len(t, main, 1, "the apply is sent")
			} else {
				assert.Empty(t, main, "the apply would change nothing")
			}
		})
	}
}

// The main namespace as the render makes it -- from the built-in default template, from a template whose
// objects hold the namespace, from one that holds none and from one that renders it as unmanaged -- is
// applied once: the next pass, which finds the release up to date and takes the namespace from the
// analysis of the render, sends no apply.
func TestApplyMainNamespace_AppliesARenderOnce(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "templates", "default.yaml"))
	require.NoError(t, err)
	defaultTemplate := new(v1alpha2.ProjectTemplate)
	require.NoError(t, yaml.Unmarshal(raw, defaultTemplate))
	project := func() *v1alpha3.Project {
		return &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "proj", Annotations: map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"}},
			Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: defaultTemplate.Name, Parameters: map[string]any{"podSecurityProfile": "Baseline"}},
		}
	}
	fromDefault, err := render.ManifestsOnto(defaultTemplate, project(), nil)
	require.NoError(t, err)

	renderer, err := helm.NewRenderOnly("../../../helmlib", logr.Discard())
	require.NoError(t, err)
	for name, manifests := range map[string]string{
		"the default template": fromDefault,
		"objects holding the namespace": "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n  labels:\n    security.deckhouse.io/pod-policy: baseline\n  annotations:\n    team: a\n" +
			"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n",
		"objects without the namespace": "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n",
		"an unmanaged namespace": "---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: proj\n  labels:\n    " + v1alpha3.ResourceLabelUnmanaged + ": \"true\"\n    team: a\n" +
			"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n",
	} {
		t.Run(name, func(t *testing.T) {
			outcome, err := renderer.AnalyzeManifests(project(), manifests)
			require.NoError(t, err)
			require.NotNil(t, outcome.Namespace, "the render hands the namespace over")
			assert.True(t, onlyNameLabelsAnnotations(outcome.Namespace), "the render carries only metadata: %v", outcome.Namespace.Object)

			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj", UID: "uid-proj"}}
			m, _, applies := adoptedProjectManager(t, "", ns)
			for range 2 {
				require.NoError(t, m.applyMainNamespace(context.Background(), adoptedProject("uid-proj"), outcome, "uid-proj", false))
			}
			assert.Len(t, appliesOf(*applies, mainNamespaceFieldOwner), 1, "the second pass sends no apply")
			assert.Len(t, appliesOf(*applies, keepFieldOwner), 1, "nor of keep")
		})
	}
}

// The metadata of the namespace comes from an informer of its own, which can lag behind the Namespace whose
// change woke the project: the apply is sent then, whatever the metadata shows.
func TestApplyMainNamespace_AppliesWhenTheMetadataLags(t *testing.T) {
	rendered := renderedAdoptedNamespace()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "proj", UID: "uid-proj", Labels: rendered.GetLabels(),
		ManagedFields: []metav1.ManagedFieldsEntry{applyEntry(mainNamespaceFieldOwner, rendered.GetLabels(), nil)},
	}}
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	applies := new([]appliedNamespace)
	funcs := namespaceApplies(applies, "")
	funcs.Get = func(ctx context.Context, c client.WithWatch, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
		if err := c.Get(ctx, key, object, opts...); err != nil {
			return err
		}
		if metadata, ok := object.(*metav1.PartialObjectMetadata); ok {
			metadata.ResourceVersion = "1"
		}
		return nil
	}
	c := ownershipFixture(scheme).WithObjects(ns).WithInterceptorFuncs(withApplyAsPatch(funcs)).Build()
	m := New(c, &fakeHelmClient{}, logr.Discard())

	require.NoError(t, m.applyMainNamespace(context.Background(), adoptedProject("uid-proj"), helm.ReleaseOutcome{Namespace: rendered}, "uid-proj", false))
	assert.Len(t, appliesOf(*applies, mainNamespaceFieldOwner), 1, "the metadata of another resourceVersion does not count")
	assert.Len(t, appliesOf(*applies, keepFieldOwner), 1, "nor for keep")
}

func modeObjects() (*v1alpha3.Project, *corev1.Namespace, *v1alpha2.ProjectTemplate) {
	project := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name: "proj", UID: "proj-uid", Generation: 2,
			Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"},
			Annotations: map[string]string{
				v1alpha3.ProjectAnnotationAdoptedNamespaceUID:     "uid-proj",
				v1alpha3.ProjectAnnotationAdoptedGeneration:       "2",
				v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true",
			},
		},
		Spec: v1alpha3.ProjectSpec{ProjectTemplateName: "default", Parameters: map[string]any{
			"networkPolicy": "NotRestricted", "podSecurityProfile": "Baseline",
			"extendedMonitoringEnabled": false, "requiredRequests": false,
		}},
	}
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "proj", UID: "uid-proj",
		Labels: map[string]string{
			v1alpha3.LabelManagedThroughNamespace: "true", v1alpha3.ResourceLabelProject: "proj",
			v1alpha3.NamespaceLabelOutsideRelease: "true", "security.deckhouse.io/pod-policy": "restricted",
		},
	}}
	template := structuredTemplate()
	template.Name = "default"
	template.Spec.ParametersSchema.OpenAPIV3Schema = map[string]any{"type": "object", "properties": map[string]any{
		"networkPolicy":             map[string]any{"type": "string"},
		"podSecurityProfile":        map[string]any{"type": "string"},
		"extendedMonitoringEnabled": map[string]any{"type": "boolean"},
		"requiredRequests":          map[string]any{"type": "boolean"},
	}}
	return project, namespace, template
}

// The mode check at the start of Handle succeeded. The old namespace stays
// in the informer even after the API server has accepted its replacement.
func TestHandle_KeepsTheOriginalUIDPastTheFirstRead(t *testing.T) {
	for _, stage := range []string{"after GET", "on apply conflict"} {
		t.Run(stage, func(t *testing.T) {
			ctx := t.Context()
			p, ns, template := modeObjects()
			p.Finalizers = []string{v1alpha3.ProjectFinalizer}
			m, c, applies := adoptedProjectManager(t, "successor", p, ns, template)
			m.helmClient = &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
			var successor corev1.Namespace
			replace := func() {
				require.NoError(t, c.Delete(ctx, ns))
				fresh := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns.Name, Labels: map[string]string{"owner": "next"}}}
				require.NoError(t, c.Create(ctx, fresh))
				require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), &successor))
				require.NotEqual(t, ns.UID, successor.UID)
				require.Len(t, *applies, 1)
				require.True(t, (*applies)[0].create)
				*applies = nil
			}
			m.apiReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					err := cl.Get(ctx, key, obj, opts...)
					if _, ok := obj.(*corev1.Namespace); ok && stage == "after GET" && successor.UID == "" {
						require.NoError(t, err)
						require.Equal(t, ns.UID, obj.GetUID())
						replace()
					}
					return err
				},
			})
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if cached, ok := obj.(*corev1.Namespace); ok {
						ns.DeepCopyInto(cached)
						return nil
					}
					return cl.Get(ctx, key, obj, opts...)
				},
				Apply: func(_ context.Context, _ client.WithWatch, _ runtime.ApplyConfiguration, _ ...client.ApplyOption) error {
					require.Equal(t, "on apply conflict", stage)
					require.Empty(t, successor.UID, "an apply was retried against the replacement")
					replace()
					return apierrors.NewConflict(corev1.Resource("namespaces"), ns.Name, errors.New("changed UID"))
				},
			})
			_, err := m.Handle(ctx, storedProject(t, c))
			require.NoError(t, err)
			require.Empty(t, *applies)
			got := storedProject(t, c)
			require.NotNil(t, got.DeletionTimestamp)
			require.Equal(t, string(ns.UID), got.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
			require.NotEmpty(t, successor.UID)
			var after corev1.Namespace
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), &after))
			require.Equal(t, successor, after)
		})
	}
}

func TestHandle_ModeNamespaceReplacement(t *testing.T) {
	for _, stage := range []string{"before Helm", "install", "upgrade", "cache miss"} {
		t.Run(stage, func(t *testing.T) {
			ctx := context.Background()
			project, ns, template := modeObjects()
			m, c, applies := adoptedProjectManager(t, "unexpected", project, ns, template)
			replace := func(ctx context.Context) {
				require.NoError(t, c.Delete(ctx, ns))
				successor := ns.DeepCopy()
				successor.ResourceVersion = ""
				successor.UID = "successor"
				successor.Labels = map[string]string{"user": "new"}
				require.NoError(t, c.Create(ctx, successor))
				require.Len(t, *applies, 1, "only the test created the successor")
				*applies = nil
			}
			h := &fakeHelmClient{applyResult: helm.ReleaseOutcome{Applied: true, Namespace: renderedAdoptedNamespace()}}
			m.helmClient = h
			switch stage {
			case "cache miss":
				m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
					Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
						if _, ok := obj.(*corev1.Namespace); ok {
							return apierrors.NewNotFound(corev1.Resource("namespaces"), key.Name)
						}
						return cl.Get(ctx, key, obj, opts...)
					},
				})
			case "before Helm":
				replace(ctx)
			case "install":
				h.noRelease = true
				h.applyResult.NamespaceOnce = renderedAdoptedNamespace()
				h.duringUpgrade = replace
			case "upgrade":
				h.duringUpgrade = replace
			}
			_, err := m.upgradeResources(ctx, storedProject(t, c), template)
			if stage == "cache miss" {
				require.NoError(t, err)
				for _, apply := range *applies {
					assert.False(t, apply.create)
				}
				require.Equal(t, string(ns.UID), storedProject(t, c).Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
				return
			}
			require.ErrorIs(t, err, errProjectEnded)
			assert.Empty(t, *applies)
			assert.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(project), new(v1alpha3.Project))))
			got := new(corev1.Namespace)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(ns), got))
			assert.Equal(t, map[string]string{"user": "new"}, got.Labels)
			assert.Empty(t, got.ManagedFields)
			assert.Empty(t, got.Annotations)
		})
	}
}

func TestHandle_KeepsNamespaceModeAfterTakingTheNamespaceParameters(t *testing.T) {
	ctx := context.Background()
	project, namespace, template := modeObjects()
	m, c, applies := adoptedProjectManager(t, "", project, namespace, template)
	// Model the generation returned by the API server for the spec write.
	m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if p, ok := obj.(*v1alpha3.Project); ok && p.Generation == 2 && p.Spec.Parameters["podSecurityProfile"] == "Restricted" {
				require.Equal(t, "3", p.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
				p.Generation++
			}
			return cl.Update(ctx, obj, opts...)
		},
	})
	var specAtUpgrade map[string]any
	rendered := renderedAdoptedNamespace()
	labels := rendered.GetLabels()
	labels["security.deckhouse.io/pod-policy"] = "baseline"
	rendered.SetLabels(labels)
	rendered.SetAnnotations(map[string]string{"scheduler.alpha.kubernetes.io/node-selector": "stale"})
	m.helmClient = &fakeHelmClient{
		applyResult: helm.ReleaseOutcome{Applied: true, Namespace: rendered, NamespaceOnce: rendered},
		duringUpgrade: func(context.Context) {
			specAtUpgrade = storedProject(t, c).Spec.Parameters
		},
	}

	_, err := m.Handle(ctx, storedProject(t, c))
	require.NoError(t, err)

	require.NotEmpty(t, *applies, "the reconcile applies the namespace")
	for _, apply := range *applies {
		assert.NotContains(t, apply.labels, "security.deckhouse.io/pod-policy")
		assert.NotContains(t, apply.annotations, "scheduler.alpha.kubernetes.io/node-selector")
	}
	require.NotNil(t, specAtUpgrade, "the reconcile renders the project")
	assert.Equal(t, "Restricted", specAtUpgrade["podSecurityProfile"], "the render already has the change made on the namespace")
	stored := storedProject(t, c)
	assert.Equal(t, "Restricted", stored.Spec.Parameters["podSecurityProfile"], "the change made on the namespace goes into the project")
	assert.Equal(t, "true", stored.Labels[v1alpha3.LabelManagedThroughNamespace])
	assert.Equal(t, "3", stored.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
	live := new(corev1.Namespace)
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "proj"}, live))
	assert.Equal(t, "true", live.Labels[v1alpha3.LabelManagedThroughNamespace])
	assert.Equal(t, "restricted", live.Labels["security.deckhouse.io/pod-policy"])
}

// The NamespaceDeleted condition of a project waiting for its namespace quotes the conditions of the
// namespace; until the namespace controller sets them, it says that there are none yet, not that nothing
// remains: the namespace may still hold everything.
func TestNamespaceTerminationSummary(t *testing.T) {
	assert.Equal(t, "the namespace reports no deletion conditions yet", namespaceTerminationSummary(&corev1.Namespace{}))
	assert.Equal(t, "NamespaceContentRemaining: Some resources are remaining: pods. has 1 resource instances",
		namespaceTerminationSummary(&corev1.Namespace{Status: corev1.NamespaceStatus{Conditions: []corev1.NamespaceCondition{
			{Type: corev1.NamespaceContentRemaining, Status: corev1.ConditionTrue, Message: "Some resources are remaining: pods. has 1 resource instances"},
			{Type: corev1.NamespaceDeletionDiscoveryFailure, Status: corev1.ConditionFalse, Message: "All resources successfully discovered"},
		}}}))
}

func TestReleasedProjectCompatibility(t *testing.T) {
	const key = "projects.deckhouse.io/released-from-template"
	for _, variant := range []string{"namespace", "released", "aborted", "promoting", "returning", "empty", "future", "wrong project", "wrong namespace", "unconfirmed", "additional", "successor", "stale cache"} {
		t.Run(variant, func(t *testing.T) {
			p, ns, tpl := modeObjects()
			p.Labels[v1alpha3.ResourceLabelProject] = p.Name
			p.Finalizers = []string{v1alpha3.ProjectFinalizer}
			p.Status.ObservedGeneration = p.Generation
			p.Status.Namespaces = []v1alpha3.NamespaceStatus{{Name: p.Name, Kind: v1alpha3.NamespaceKindMain}}
			p.Status.State = v1alpha3.ProjectStateDeployed
			p.SetConditionTrue("ManagementModeReady")
			marker := "v1/namespace/proj-uid/uid-proj"
			switch variant {
			case "released", "aborted", "promoting", "returning":
				marker = "v1/" + variant + "/proj-uid/uid-proj"
			case "empty":
				marker = ""
			case "future":
				marker = "v2/namespace/proj-uid/uid-proj"
			case "wrong project":
				marker = "v1/namespace/replaced/uid-proj"
			case "wrong namespace":
				marker = "v1/namespace/proj-uid/other"
			case "unconfirmed":
				p.Status.Conditions = nil
			}
			p.Annotations[key] = marker
			m, c, applies := adoptedProjectManager(t, "unexpected", p, ns, tpl)
			if variant == "additional" {
				require.NoError(t, c.Create(t.Context(), &v1alpha3.ProjectNamespace{ObjectMeta: metav1.ObjectMeta{Name: "extra", Namespace: p.Name}}))
			}
			before := storedProject(t, c)
			cached := before.DeepCopy()
			if variant == "stale cache" {
				delete(cached.Annotations, key)
			}
			_, err := m.Handle(t.Context(), cached)
			require.NoError(t, err)
			require.Equal(t, before, storedProject(t, c))
			require.Empty(t, *applies)
			require.NoError(t, c.Delete(t.Context(), ns))
			if variant == "successor" {
				ns.UID = "other"
				ns.ResourceVersion = ""
				require.NoError(t, c.Create(t.Context(), ns))
			}
			_, err = m.Handle(t.Context(), before.DeepCopy())
			require.NoError(t, err)
			stored := storedProject(t, c)
			if variant != "namespace" && variant != "aborted" && variant != "released" && variant != "stale cache" && variant != "successor" {
				require.Equal(t, before, stored)
				return
			}
			require.False(t, stored.DeletionTimestamp.IsZero())
			// The fake client does not increment generation on DELETE as the
			// API server does. With an unverified generation keep the finalizer.
			_, err = m.Delete(t.Context(), stored)
			require.NoError(t, err)
			require.Equal(t, stored, storedProject(t, c))
			stored.Generation++
			if variant == "successor" {
				m, c, applies = adoptedProjectManager(t, "unexpected", stored, ns)
			} else {
				m, c, applies = adoptedProjectManager(t, "unexpected", stored)
			}
			_, err = m.Delete(t.Context(), stored)
			require.NoError(t, err)
			require.True(t, apierrors.IsNotFound(c.Get(t.Context(), client.ObjectKeyFromObject(p), new(v1alpha3.Project))))
			require.Empty(t, *applies)
		})
	}
}

func TestReleasedProjectFinalizerRequiresUniqueEvidence(t *testing.T) {
	for _, tc := range []string{"confirmed", "missing adopted", "missing outside", "additional label", "duplicate", "contradiction", "stale generation", "conflict"} {
		t.Run(tc, func(t *testing.T) {
			p, ns, _ := modeObjects()
			now := metav1.Now()
			p.DeletionTimestamp = &now
			p.Labels[v1alpha3.ResourceLabelProject] = p.Name
			p.Annotations[v1alpha3.ProjectAnnotationReleased] = "v1/released/proj-uid/uid-proj"
			p.Finalizers = []string{"example.org/retain", v1alpha3.ProjectFinalizer}
			p.Status.ObservedGeneration = p.Generation
			p.Generation++
			p.Status.State = v1alpha3.ProjectStateDeployed
			p.Status.Namespaces = []v1alpha3.NamespaceStatus{{Name: p.Name, Kind: v1alpha3.NamespaceKindMain}}
			p.SetConditionTrue("ManagementModeReady")
			ns.DeletionTimestamp = &now
			ns.Labels[v1alpha3.NamespaceLabelAdopted] = "true"
			ns.Finalizers = []string{"example.org/work"}
			switch tc {
			case "duplicate", "contradiction":
				second := p.Status.Conditions[0]
				if tc == "contradiction" {
					second.Status = corev1.ConditionFalse
				}
				p.Status.Conditions = append(p.Status.Conditions, second)
			case "missing adopted":
				delete(ns.Labels, v1alpha3.NamespaceLabelAdopted)
			case "missing outside":
				delete(ns.Labels, v1alpha3.NamespaceLabelOutsideRelease)
			case "additional label":
				ns.Labels[v1alpha3.ResourceLabelProjectNamespace] = ""
			case "stale generation":
				p.Generation++
			}
			m, c, _ := adoptedProjectManager(t, "unexpected", p, ns)
			before := storedProject(t, c)
			count := 0
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				count++
				payload, err := patch.Data(obj)
				require.NoError(t, err)
				require.JSONEq(t, fmt.Sprintf(`{"metadata":{"resourceVersion":%q,"finalizers":["example.org/retain"]}}`, before.ResourceVersion), string(payload))
				if tc == "conflict" {
					other := before.DeepCopy()
					other.Annotations[v1alpha3.ProjectAnnotationReleased] = "unsupported"
					require.NoError(t, cl.Update(ctx, other))
				}
				return cl.Patch(ctx, obj, patch, opts...)
			}})
			_, err := m.Delete(t.Context(), before.DeepCopy())
			if tc == "conflict" {
				require.True(t, apierrors.IsConflict(err))
				_, err = m.Delete(t.Context(), before.DeepCopy())
				require.NoError(t, err)
				require.Equal(t, 1, count)
				require.Equal(t, before.Finalizers, storedProject(t, c).Finalizers)
			} else if tc == "confirmed" {
				require.NoError(t, err)
				require.Equal(t, 1, count)
				require.Equal(t, []string{"example.org/retain"}, storedProject(t, c).Finalizers)
			} else {
				require.NoError(t, err)
				require.Zero(t, count)
				require.Equal(t, before, storedProject(t, c))
			}
		})
	}
}
