/*
Copyright 2023 Flant JSC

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

package template

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/flant/kube-client/client"
	"github.com/mitchellh/copystructure"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
)

// StepsStorage is the storage if bashible steps for a particular steps target
type StepsStorage struct {
	rootDir string

	m sync.RWMutex
	// cache all system scripts with lazy load
	systemScripts map[string]map[string][]byte

	nodeGroupConfigurations      map[string][]*nodeConfigurationScript
	nodeGroupConfigurationsQueue chan nodeConfigurationQueueAction

	configurationsChanged chan struct{}
	emitter               changesEmitter

	cloudProviderStepSecrets  map[string]cloudProviderStepsSecret
	infraProviderStepSecrets  map[string]infraProviderStepsSecret
	infraProviderSeq          uint64
	infraProviderClient       client.Client
	infraProviderCtx          context.Context
	cloudProviderStepsChanged chan struct{}
}

type nodeConfigurationQueueAction struct {
	action    string
	newObject *unstructured.Unstructured
	oldObject *unstructured.Unstructured
}

type nodeConfigurationScript struct {
	Name    string
	Bundle  []string
	Content string
}

// NewStepsStorage creates StepsStorage for target and cloud provider.
func NewStepsStorage(ctx context.Context, rootDir string, ngConfigFactory dynamicinformer.DynamicSharedInformerFactory) *StepsStorage {
	ss := &StepsStorage{
		rootDir:                      rootDir,
		systemScripts:                make(map[string]map[string][]byte),
		nodeGroupConfigurations:      make(map[string][]*nodeConfigurationScript),
		nodeGroupConfigurationsQueue: make(chan nodeConfigurationQueueAction, 100),
		configurationsChanged:        make(chan struct{}, 1),
		cloudProviderStepSecrets:     make(map[string]cloudProviderStepsSecret),
		infraProviderStepSecrets:     make(map[string]infraProviderStepsSecret),
		cloudProviderStepsChanged:    make(chan struct{}, 1),
	}

	ss.subscribeOnCRD(ctx, ngConfigFactory)
	return ss
}

func (s *StepsStorage) Render(target, provider string, templateContext map[string]interface{}, ng ...string) (map[string]string, error) {
	steps, err := s.renderSystemScripts(target, provider, templateContext)
	if err != nil {
		return nil, err
	}

	if len(ng) > 0 {
		s.addNodeGroupConfigurations(steps, s.snapshotNodeGroupConfigurations(ng[0]), templateContext)
	}

	return steps, nil
}

func (s *StepsStorage) addNodeGroupConfigurations(steps map[string]string, configurations []*nodeConfigurationScript, templateContext map[string]any) {
	userConfigurations, err := renderNodeGroupConfigurations(configurations, templateContext)
	if err != nil {
		klog.Errorf("Render user NodeGroupConfigurations failed: %s", err)
		return
	}

	for k, v := range userConfigurations {
		if _, ok := steps[k]; ok {
			klog.Errorf("NodeGroupConfigurations conflicts with system script: %s", k)
			continue
		}

		steps[k] = v
	}
}

func (s *StepsStorage) OnNodeGroupConfigurationsChanged() chan struct{} {
	return s.configurationsChanged
}

func (s *StepsStorage) subscribeOnCRD(ctx context.Context, ngConfigFactory dynamicinformer.DynamicSharedInformerFactory) {
	if ngConfigFactory == nil {
		return
	}

	go s.emitter.runBufferedEmitter(s.configurationsChanged)
	go s.runNodeConfigurationQueue(ctx)

	// Launch the informer
	ginformer := ngConfigFactory.ForResource(schema.GroupVersionResource{
		Group:    "deckhouse.io",
		Version:  "v1alpha1",
		Resource: "nodegroupconfigurations",
	})

	informer := ginformer.Informer()
	_ = informer.SetWatchErrorHandler(cache.DefaultWatchErrorHandler)
	_ = informer.SetTransform(dropManagedFields)

	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			s.nodeGroupConfigurationsQueue <- nodeConfigurationQueueAction{
				action:    "add",
				newObject: obj.(*unstructured.Unstructured),
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			s.nodeGroupConfigurationsQueue <- nodeConfigurationQueueAction{
				action:    "update",
				newObject: newObj.(*unstructured.Unstructured),
				oldObject: oldObj.(*unstructured.Unstructured),
			}
		},
		DeleteFunc: func(obj interface{}) {
			s.nodeGroupConfigurationsQueue <- nodeConfigurationQueueAction{
				action:    "delete",
				oldObject: obj.(*unstructured.Unstructured),
			}
		},
	})

	go informer.Run(ctx.Done())

	// Wait for the first sync of the informer cache, should not take long
	if !cache.WaitForCacheSync(ctx.Done(), informer.HasSynced) {
		klog.Fatalf("unable to sync caches: %v", ctx.Err())
	}
}

func (s *StepsStorage) renderSystemScripts(target, provider string, templateContext map[string]interface{}) (map[string]string, error) {
	steps, _, err := s.renderSystemScriptsWithProviderTemplates(target, provider, templateContext)
	return steps, err
}

func (s *StepsStorage) renderSystemScriptsWithProviderTemplates(target, provider string, templateContext map[string]any) (map[string]string, map[string][]byte, error) {
	var (
		providerTemplates      map[string][]byte
		hasProviderStepsSecret bool
		err                    error
	)

	if target == "all" {
		providerTemplates, hasProviderStepsSecret, err = s.cloudProviderStepsFor(provider)
		if err != nil {
			return nil, nil, err
		}
	}

	filesystemProvider := provider
	if hasProviderStepsSecret {
		// Read only common Deckhouse steps from the image.
		// Provider-specific steps will be taken from the Secret.
		filesystemProvider = ""
	}

	key := fmt.Sprintf(keyPattern, target, filesystemProvider)

	s.m.RLock()
	templates, ok := s.systemScripts[key]
	s.m.RUnlock()

	if !ok {
		templates, err = s.loadTemplates(target, filesystemProvider)
		if err != nil {
			return nil, nil, err
		}
	}

	if hasProviderStepsSecret {
		combinedTemplates := make(
			map[string][]byte,
			len(templates)+len(providerTemplates),
		)

		for name, content := range templates {
			combinedTemplates[name] = content
		}
		for name, content := range providerTemplates {
			combinedTemplates[name] = content
		}

		templates = combinedTemplates
	}

	data, err := copystructure.Copy(templateContext)
	if err != nil {
		return nil, nil, fmt.Errorf("copy template context: %w", err)
	}

	sharedData := data.(map[string]any)
	sharedData["Files"] = Files{}

	steps := make(map[string]string, len(templates))
	for name, content := range templates {
		var step *RenderedTemplate
		if _, fromSecret := providerTemplates[name]; fromSecret {
			step, err = RenderTemplate(name, content, templateContext)
		} else {
			step, err = renderSharedTemplate(name, content, sharedData)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("cannot render template %q: %v", name, err)
		}
		steps[step.FileName] = step.Content.String()
	}

	return steps, providerTemplates, nil
}

func renderCloudProviderSteps(steps map[string]string, providerTemplates map[string][]byte, templateContext map[string]any) error {
	for name, content := range providerTemplates {
		step, err := RenderTemplate(name, content, templateContext)
		if err != nil {
			return fmt.Errorf("cannot render template %q: %v", name, err)
		}

		steps[step.FileName] = step.Content.String()
	}

	return nil
}

func (s *StepsStorage) loadTemplates(target, provider string) (map[string][]byte, error) {
	templates := make(map[string][]byte)
	dirs := s.lookupDirs(target, provider)
	for _, dir := range dirs {
		err := s.readTemplates(dir, templates)
		if err != nil {
			return nil, err
		}
	}

	key := fmt.Sprintf(keyPattern, target, provider)
	s.m.Lock()
	s.systemScripts[key] = templates
	s.m.Unlock()

	return templates, nil
}

// $target:$bundle:$provider
var keyPattern = "%s:%s"

// Expected fs hierarchy so far
//
//	bashible/{target}
//	bashible/common-steps/{target}
//	cloud-providers/{provider}/bashible/{target}
//	cloud-providers/{provider}/bashible/common-steps/{target}
//
// Where
//
//	target   = "all"
//	provider = "" | "aws" | "gcp" | "openstack" | ...
func (s *StepsStorage) lookupDirs(target, provider string) []string {
	dirs := []string{
		filepath.Join(s.rootDir, "bashible", "common-steps", target),
	}

	// Are we in the cloud?
	if provider != "" {
		dirs = append(dirs,
			filepath.Join(s.rootDir, "cloud-providers", provider, "bashible", "common-steps", target),
		)
	}

	return dirs
}

func (s *StepsStorage) readTemplates(baseDir string, templates map[string][]byte) error {
	return filepath.Walk(baseDir, func(path string, info os.FileInfo, err error) error {
		if os.IsNotExist(err) {
			return filepath.SkipDir
		}

		if err != nil {
			return err
		}

		if info.IsDir() || !strings.HasSuffix(info.Name(), ".sh.tpl") {
			// not template
			return nil
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		templates[info.Name()] = content
		return nil
	})
}

func (s *StepsStorage) AddNodeGroupConfiguration(nc *NodeGroupConfiguration) {
	name := nc.GenerateScriptName()
	klog.Infof("Adding NodeGroupConfiguration %s to context", name)
	ngPairs := generateNgPairs(nc.Spec.NodeGroups)

	sc := nodeConfigurationScript{
		Name:    name,
		Bundle:  nc.Spec.Bundles,
		Content: nc.Spec.Content,
	}

	s.m.Lock()
	defer s.m.Unlock()
	for _, ngPair := range ngPairs {
		if m, ok := s.nodeGroupConfigurations[ngPair]; ok {
			m = append(m, &sc)
			s.nodeGroupConfigurations[ngPair] = m
		} else {
			s.nodeGroupConfigurations[ngPair] = []*nodeConfigurationScript{&sc}
		}
	}
}

func (s *StepsStorage) RemoveNodeGroupConfiguration(nc *NodeGroupConfiguration) {
	name := nc.GenerateScriptName()
	klog.Infof("Removing NodeGroupConfiguration %s from context", name)
	ngPairs := generateNgPairs(nc.Spec.NodeGroups)

	s.m.Lock()
	defer s.m.Unlock()
	for _, ngPair := range ngPairs {
		if configs, ok := s.nodeGroupConfigurations[ngPair]; ok {
			for i, v := range configs {
				if v.Name == name {
					configs = append(configs[:i], configs[i+1:]...)
					break
				}
			}
			s.nodeGroupConfigurations[ngPair] = configs
		}
	}
}

func (s *StepsStorage) snapshotNodeGroupConfigurations(ng string) []*nodeConfigurationScript {
	keyNg := fmt.Sprintf("*:%s", ng)
	wildcard := "*:*"

	s.m.RLock()
	defer s.m.RUnlock()

	ngConfigs := s.nodeGroupConfigurations[keyNg]
	wildcardConfigs := s.nodeGroupConfigurations[wildcard]
	configurations := make([]*nodeConfigurationScript, 0, len(ngConfigs)+len(wildcardConfigs))
	configurations = append(configurations, ngConfigs...)
	configurations = append(configurations, wildcardConfigs...)

	return configurations
}

func renderNodeGroupConfigurations(configurations []*nodeConfigurationScript, templateContext map[string]any) (map[string]string, error) {
	const autoGenHeader = `
### Auto-generated NGC header start ###
case $(bb-is-bundle) in
	%s) ;;
	*) exit 0 ;;
esac
### Auto-generated NGC header end ###
`

	steps := make(map[string]string, len(configurations))
	for _, sc := range configurations {
		step, err := RenderTemplate(sc.Name, []byte(sc.Content), templateContext)
		if err != nil {
			return nil, fmt.Errorf("cannot render node configuration %q: %v", sc.Name, err)
		}
		var ngcHeader string
		if !slices.Contains(sc.Bundle, "*") {
			bundles := strings.Join(sc.Bundle, "|")

			ngcHeader = fmt.Sprintf(autoGenHeader, bundles)
		}

		steps[step.FileName] = fmt.Sprintf("%s\n%s", ngcHeader, step.Content.String())
	}

	return steps, nil
}

func (s *StepsStorage) runNodeConfigurationQueue(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return

		case event := <-s.nodeGroupConfigurationsQueue:
			switch event.action {
			case "add":
				var ngc NodeGroupConfiguration
				err := fromUnstructured(event.newObject, &ngc)
				if err != nil {
					klog.Errorf("Convert from unstructured failed: %s", err)
					continue
				}
				s.AddNodeGroupConfiguration(&ngc)

			case "update":
				var newConf NodeGroupConfiguration
				err := fromUnstructured(event.newObject, &newConf)
				if err != nil {
					klog.Errorf("Convert from unstructured failed: %s", err)
					continue
				}

				var oldConf NodeGroupConfiguration
				err = fromUnstructured(event.oldObject, &oldConf)
				if err != nil {
					klog.Errorf("Convert from unstructured failed: %s", err)
					continue
				}

				if newConf.Spec.IsEqual(oldConf.Spec) {
					continue
				}

				s.RemoveNodeGroupConfiguration(&oldConf)
				s.AddNodeGroupConfiguration(&newConf)

			case "delete":
				var ngc NodeGroupConfiguration
				err := fromUnstructured(event.oldObject, &ngc)
				if err != nil {
					klog.Errorf("Convert from unstructured failed: %s", err)
					continue
				}
				s.RemoveNodeGroupConfiguration(&ngc)
			}

			s.emitter.emitChanges()
		}
	}
}
