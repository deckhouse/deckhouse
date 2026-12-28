// Copyright 2021 Flant JSC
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

package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/go-openapi/spec"
	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/validate"
	"github.com/go-openapi/validate/post"
	"github.com/hashicorp/go-multierror"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	transformer "github.com/deckhouse/deckhouse/dhctl/pkg/config/schema"
)

// SchemaStore is safe for concurrent use: provider schemas can be loaded with
// LoadProviderDir while other goroutines validate. mu guards cache,
// moduleConfigsCache, modulesCache, providerDigests, providerIndexes and providerBundles.
type SchemaStore struct {
	mu                 sync.RWMutex
	candiDir           string
	cache              map[SchemaIndex]*spec.Schema
	moduleConfigsCache map[string]*spec.Schema
	modulesCache       map[string]struct{}
	conversionsStore   *conversion.ConversionsStore
	providerDigests    map[string]string
	providerIndexes    map[string][]SchemaIndex
	providerBundles    map[string]*providerBundleSchemaCache
}

type providerBundleSchemaCache struct {
	provider string
	digest   string
	schemas  map[SchemaIndex]*spec.Schema
}

var (
	once  sync.Once
	store *SchemaStore
)

type validateOptions struct {
	omitDocInError          bool
	commanderMode           bool
	strictUnmarshal         bool
	validateExtensions      bool
	requiredSSHHost         bool
	collectAllErrors        bool
	skipSchemaValidation    bool
	deferProviderValidation bool
	operation               string
	downloadRootDir         string
	providerBundleDir       string
	providerBundleDirSet    bool
	allowOfflineBundle      bool
	clusterModuleConfigs    []*ModuleConfig
}

type ValidateOption func(o *validateOptions)

// ValidateOptionOmitDocInError configures whether to exclude the original document
// from validation error messages. By default, the document is included.
// When this option is enabled, the document will be omitted from errors.
func ValidateOptionOmitDocInError(v bool) ValidateOption {
	return func(o *validateOptions) {
		o.omitDocInError = v
	}
}

func ValidateOptionCommanderMode(v bool) ValidateOption {
	return func(o *validateOptions) {
		o.commanderMode = v
	}
}

func ValidateOptionStrictUnmarshal(v bool) ValidateOption {
	return func(o *validateOptions) {
		o.strictUnmarshal = v
	}
}

func ValidateOptionValidateExtensions(v bool) ValidateOption {
	return func(o *validateOptions) {
		o.validateExtensions = v
	}
}

func ValidateOptionRequiredSSHHost(v bool) ValidateOption {
	return func(o *validateOptions) {
		o.requiredSSHHost = v
	}
}

// ValidateOptionCollectAllErrors makes ParseConfigFromData accumulate per-doc
// errors into a *ValidationError instead of returning on the first one. Off
// by default — bootstrap CLI keeps its fail-fast semantics. Validators that
// want multi-error UX enable this.
func ValidateOptionCollectAllErrors(v bool) ValidateOption {
	return func(o *validateOptions) {
		o.collectAllErrors = v
	}
}

// ValidateOptionSkipSchemaValidation makes parseDocument skip schemaStore
// OpenAPI checks and just categorize a document by its kind. Use it for
// "intent extraction" passes — domain analyzers (e.g. CNI mismatch) that
// must read the user's cluster intent without re-running schema checks the
// schema-validator pass has already done.
func ValidateOptionSkipSchemaValidation(v bool) ValidateOption {
	return func(o *validateOptions) {
		o.skipSchemaValidation = v
	}
}

func ValidateOptionOperation(op string) ValidateOption {
	return func(o *validateOptions) {
		o.operation = op
	}
}

func ValidateOptionDownloadRootDir(dir string) ValidateOption {
	return func(o *validateOptions) {
		o.downloadRootDir = dir
	}
}

func ValidateOptionProviderBundleDir(dir string) ValidateOption {
	return func(o *validateOptions) {
		o.providerBundleDir = dir
		o.providerBundleDirSet = true
	}
}

func ValidateOptionAllowOfflineBundle(v bool) ValidateOption {
	return func(o *validateOptions) {
		o.allowOfflineBundle = v
	}
}

func ValidateOptionDeferProviderValidation(v bool) ValidateOption {
	return func(o *validateOptions) {
		o.deferProviderValidation = v
	}
}

// ValidateOptionModuleConfigsFromCluster adds ModuleConfigs read from the cluster to a parse of request
// documents. A ModuleConfig with the same name among the documents wins.
func ValidateOptionModuleConfigsFromCluster(mcs []*ModuleConfig) ValidateOption {
	return func(o *validateOptions) {
		o.clusterModuleConfigs = mcs
	}
}

// schemaStorePaths lists where the store reads schemas from at creation. A provider bundle is
// not among them: its schemas are loaded when that bundle is prepared, by LoadProviderDir.
func schemaStorePaths(globalOptions *options.GlobalOptions, paths ...string) []string {
	candiDir := options.DefaultCandiDir
	if globalOptions != nil && globalOptions.CandiDir != "" {
		candiDir = globalOptions.CandiDir
	}
	paths = append([]string{candiDir}, paths...)

	pathsStr := strings.TrimSpace(os.Getenv("DHCTL_CLI_ADDITIONAL_SCHEMAS_PATHS"))
	if pathsStr != "" {
		for p := range strings.SplitSeq(pathsStr, ",") {
			paths = append(paths, strings.TrimSpace(p))
		}
	}

	return paths
}

func NewSchemaStore(globalOptions *options.GlobalOptions, paths ...string) *SchemaStore {
	return newOnceSchemaStore(globalOptions, schemaStorePaths(globalOptions, paths...))
}

type NewSchemaStoreFromPathsOptions struct {
	Paths []string
}

func NewSchemaStoreFromPaths(globalOptions *options.GlobalOptions, opts NewSchemaStoreFromPathsOptions) *SchemaStore {
	return newSchemaStore(globalOptions, schemaStorePaths(globalOptions, opts.Paths...))
}

func NewIsolatedSchemaStore(globalOptions *options.GlobalOptions, paths ...string) *SchemaStore {
	return newSchemaStore(globalOptions, schemaStorePaths(globalOptions, paths...))
}

func newOnceSchemaStore(globalOptions *options.GlobalOptions, schemasDir []string) *SchemaStore {
	once.Do(func() {
		store = newSchemaStore(globalOptions, schemasDir)
	})
	return store
}

func newSchemaStore(globalOptions *options.GlobalOptions, schemasDir []string) *SchemaStore {
	candiDir := options.DefaultCandiDir
	if globalOptions != nil && globalOptions.CandiDir != "" {
		candiDir = globalOptions.CandiDir
	}
	st := &SchemaStore{
		candiDir:           candiDir,
		cache:              make(map[SchemaIndex]*spec.Schema),
		moduleConfigsCache: make(map[string]*spec.Schema),
		modulesCache:       make(map[string]struct{}),
		providerDigests:    make(map[string]string),
		providerIndexes:    make(map[string][]SchemaIndex),
		providerBundles:    make(map[string]*providerBundleSchemaCache),
	}

	st.conversionsStore = conversion.NewConversionsStore()

	ctx := context.Background()

	walkFunc := func(path string, info os.FileInfo, err error) error {
		if info == nil {
			return nil
		}

		if _, ok := schemaFileNames[info.Name()]; ok {
			if uploadError := st.UploadByPath(path); uploadError != nil {
				return uploadError
			}
		}

		return nil
	}

	for _, d := range schemasDir {
		err := filepath.Walk(d, walkFunc)
		if err != nil {
			panic(err)
		}
	}

	// fallback to default
	modulesDir := options.DefaultModulesDir
	globalHookModule := options.DefaultGlobalHooksModule
	if globalOptions != nil && globalOptions.ModulesDir != "" {
		modulesDir = globalOptions.ModulesDir
		globalHookModule = globalOptions.GlobalHooksModule
	}

	entries, err := os.ReadDir(modulesDir)
	if err != nil {
		// autoconverger and state exporter do not contains module dir
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Modules dir %s not found", modulesDir))
		return st
	}

	loadConversions := func(path, moduleName string) error {
		conversionPath := filepath.Join(filepath.Dir(path), "conversions")
		stat, err := os.Stat(conversionPath)
		if err == nil && stat.IsDir() {
			err := st.conversionsStore.Add(moduleName, conversionPath)
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Found conversion for module %s. Latest version: %d", moduleName, st.conversionsStore.Get(moduleName).LatestVersion()))

			return err
		}
		return nil
	}

	loadConfigValuesSchema := func(path, moduleName string) error {
		content, err := os.ReadFile(path)
		var schema *spec.Schema

		switch {
		case err == nil:
			schema = new(spec.Schema)
			if err := yaml.Unmarshal(content, schema); err != nil {
				return err
			}

			if err := spec.ExpandSchema(schema, schema, nil); err != nil {
				return err
			}

			schema = transformer.TransformSchema(
				schema,
				&transformer.AdditionalPropertiesTransformer{},
			)

			if err := loadConversions(path, moduleName); err != nil {
				return err
			}

			st.moduleConfigsCache[moduleName] = schema

		case errors.Is(err, os.ErrNotExist):
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Openapi spec not found for module %s", moduleName))
		default:
			return err
		}

		return nil
	}

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		moduleName := strings.TrimLeft(name, "0123456789-")
		st.modulesCache[moduleName] = struct{}{}
		p := path.Join(modulesDir, name, "openapi", "config-values.yaml")
		if err := loadConfigValuesSchema(p, moduleName); err != nil {
			// We don't expect panic here our logger does not support log.Fatal
			panic(err)
		}
		candiOpenAPIDir := filepath.Join(modulesDir, name, "candi", "openapi")
		if _, err := os.Stat(candiOpenAPIDir); err == nil {
			if err := filepath.Walk(candiOpenAPIDir, walkFunc); err != nil {
				panic(err)
			}
		}
	}

	err = loadConfigValuesSchema(path.Join(globalHookModule, "openapi", "config-values.yaml"), "global")
	if err != nil {
		// We don't expect panic here our logger does not support log.Fatal
		panic(err)
	}

	return st
}

func (s *SchemaStore) Get(index *SchemaIndex) *spec.Schema {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cache[*index]
}

func (s *SchemaStore) getSchema(index *SchemaIndex, providerBundleDir string) *spec.Schema {
	if providerBundleDir != "" {
		s.mu.RLock()
		bundle := s.providerBundles[filepath.Clean(providerBundleDir)]

		var schema *spec.Schema
		if bundle != nil {
			schema = bundle.schemas[*index]
		}

		s.mu.RUnlock()

		if schema != nil {
			return schema
		}
	}

	return s.Get(index)
}

func (s *SchemaStore) HasSchemaForModuleConfig(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.moduleConfigsCache[name]
	return ok
}

func (s *SchemaStore) GetModuleConfigSchema(name string) (*spec.Schema, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res, ok := s.moduleConfigsCache[name]
	if !ok {
		return nil, fmt.Errorf("schema for %s not found", name)
	}

	return res, nil
}

func (s *SchemaStore) GetModuleConfigVersion(name string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	schema, ok := s.moduleConfigsCache[name]
	if ok {
		if len(schema.VendorExtensible.Extensions) > 0 {
			v, ok := schema.VendorExtensible.Extensions["x-config-version"]
			if ok {
				return int(v.(float64))
			}
		}
		return 1
	}

	return 1
}

func (s *SchemaStore) Validate(ctx context.Context, doc *[]byte, opts ...ValidateOption) (*SchemaIndex, error) {
	var index SchemaIndex

	err := yaml.Unmarshal(*doc, &index)
	if err != nil {
		return nil, fmt.Errorf("Schema index unmarshal failed: %w", err)
	}

	err = s.ValidateWithIndex(ctx, &index, doc, opts...)
	return &index, err
}

// v1alpha1 was changed to v1 in-place. To keep the backward compatibility we check old and new schemas
func (s *SchemaStore) getV1alpha1CompatibilitySchema(index *SchemaIndex, providerBundleDir string) *spec.Schema {
	schema := s.getSchema(index, providerBundleDir)
	if schema == nil && index.Version == "deckhouse.io/v1alpha1" {
		index.Version = "deckhouse.io/v1"
		return s.getSchema(index, providerBundleDir)
	}

	return schema
}

// ValidateWithIndex
// validate one document with schema
// two separated kinds will validate: ModuleConfig and another kinds with schema eg InitConfiguration
// if schema not fount then return ErrSchemaNotFound
// if schema not found for ModuleConfig then return ErrSchemaNotFound also
func (s *SchemaStore) ValidateWithIndex(ctx context.Context, index *SchemaIndex, doc *[]byte, opts ...ValidateOption) error {
	options := applyOptions(opts...)
	if !index.IsValid() {
		return fmt.Errorf(
			"document must contain \"kind\" and \"apiVersion\" fields:\n\tapiVersion: %s\n\tkind: %s\n\n%s",
			index.Version, index.Kind, string(*doc),
		)
	}

	docForValidate := *doc

	var schema *spec.Schema

	if index.Kind == "ModuleConfig" {
		mc := ModuleConfig{}
		if err := yaml.Unmarshal(*doc, &mc); err != nil {
			return err
		}
		mcName := mc.GetName()
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Found module config to validate %s", mcName))

		s.mu.RLock()
		_, moduleKnown := s.modulesCache[mcName]
		loadedProvider := s.isLoadedProviderModuleLocked(mcName)
		s.mu.RUnlock()

		if !moduleKnown && mcName != "global" {
			dhlog.FromContext(ctx).DebugContext(ctx,
				fmt.Sprintf("Module %s wasn't found. It is probably a module from modulesources. Skipping it", mc.GetName()),
			)

			if loadedProvider {
				return ErrSchemaNotFound
			}

			// A module that comes from a ModuleSource is legitimately unknown here, so this
			// cannot be an error. A typo in the name is indistinguishable from one — except that
			// a typo is usually one letter away from a module that does exist, and the document
			// is otherwise silently filed away as a plain resource and configures nothing.
			if suggestion, ok := s.closestModuleName(mcName); ok {
				dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf(
					"ModuleConfig %q does not match any module in this installer image; it will be created as a plain "+
						"resource after bootstrap and will not configure anything. Did you mean %q? "+
						"If the module comes from a ModuleSource, ignore this.",
					mcName, suggestion))
			}

			return ErrSchemaNotFound
		}

		if len(mc.Spec.Settings) == 0 {
			return nil
		}

		s.mu.RLock()
		var ok bool
		schema, ok = s.moduleConfigsCache[mcName]
		s.mu.RUnlock()
		if !ok {
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Schema for module config %s wasn't found. It is probably a module from modulesources. Skipping it", mc.GetName()))
			return fmt.Errorf("Schema for module config %s not found", mcName)
		}

		if mc.Spec.Version == 0 {
			return fmt.Errorf("Version field for module config %s should be set", mcName)
		}

		var err error
		docForValidate, err = s.applyConversions(mc)
		if err != nil {
			return fmt.Errorf("Setting up validation for module config failed: %v", err)
		}
	} else {
		schema = s.getV1alpha1CompatibilitySchema(index, options.providerBundleDir)
	}

	if schema == nil {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("No schema for index %s. Skipping it", index.String()))
		// we need return error because on top level we want filter documents without index and move into resources
		return ErrSchemaNotFound
	}

	schema = transformer.TransformSchema(schema, &transformer.AdditionalPropertiesTransformer{})

	warnDeprecatedFields(ctx, index, extractMetadataName(*doc), docForValidate, schema)

	isValid, err := openAPIValidate(&docForValidate, schema, options)
	if !isValid {
		if options.omitDocInError || options.commanderMode {
			return fmt.Errorf("%q document validation failed: %w", index.String(), err)
		}
		return fmt.Errorf("Document validation failed:\n---\n%s\n\n%w", string(*doc), err)
	}

	if index.Kind == ClusterConfigurationKind && !options.deferProviderValidation {
		var clusterConfig ClusterConfig
		if err := yaml.Unmarshal(docForValidate, &clusterConfig); err != nil {
			return fmt.Errorf("unmarshal cluster configuration provider: %w", err)
		}

		bundleDir := options.providerBundleDir
		if bundleDir == "" && clusterConfig.Cloud.Provider != "" {
			bundleDir = filepath.Join(s.candiDir, "cloud-providers", strings.ToLower(clusterConfig.Cloud.Provider))
		}

		if err := ValidateProviderDescriptor(clusterConfig.Cloud.Provider, bundleDir); err != nil {
			return err
		}
	}

	*doc = docForValidate

	return nil
}

func (s *SchemaStore) UploadByPath(path string) error {
	fileContent, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("Loading schema file: %v", err)
	}

	return s.upload(fileContent)
}

func (s *SchemaStore) upload(fileContent []byte) error {
	parsed, err := parseOpenAPISchemas(fileContent)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for index, schema := range parsed {
		s.cache[index] = schema
	}

	return nil
}

func parseOpenAPISchemas(fileContent []byte) (map[SchemaIndex]*spec.Schema, error) {
	openAPISchema := new(OpenAPISchema)
	if err := yaml.UnmarshalStrict(fileContent, openAPISchema); err != nil {
		return nil, fmt.Errorf("json unmarshal: %v", err)
	}

	result := make(map[SchemaIndex]*spec.Schema, len(openAPISchema.Versions))
	for _, parsedSchema := range openAPISchema.Versions {
		schema := new(spec.Schema)

		d, err := json.Marshal(parsedSchema.Schema)
		if err != nil {
			return nil, fmt.Errorf("expand the schema: %v", err)
		}

		if err := json.Unmarshal(d, schema); err != nil {
			return nil, fmt.Errorf("json marshal: %v", err)
		}

		if err := spec.ExpandSchema(schema, schema, nil); err != nil {
			return nil, fmt.Errorf("expand the schema: %v", err)
		}

		schema = transformer.TransformSchema(
			schema,
			&transformer.AdditionalPropertiesTransformer{},
		)

		result[SchemaIndex{Kind: openAPISchema.Kind, Version: parsedSchema.Version}] = schema
	}

	return result, nil
}

// schemaFileNames lists the OpenAPI schema files dhctl loads from candi trees
// and unpacked provider bundles.
var schemaFileNames = map[string]struct{}{
	"init_configuration.yaml":            {},
	"cluster_configuration.yaml":         {},
	"static_cluster_configuration.yaml":  {},
	"cloud_discovery_data.yaml":          {},
	"cloud_provider_discovery_data.yaml": {},
	"ssh_configuration.yaml":             {},
	"ssh_host_configuration.yaml":        {},
}

// ProviderSchemasLoaded reports whether schemas for this provider and digest are loaded.
func (s *SchemaStore) ProviderSchemasLoaded(provider, digest string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if digest == "" {
		return false
	}

	if s.providerDigests[provider] == digest {
		return true
	}

	for _, bundle := range s.providerBundles {
		if bundle.provider == provider && bundle.digest == digest {
			return true
		}
	}

	return false
}

func parseProviderSchemas(dir string) (map[SchemaIndex]*spec.Schema, error) {
	parsed := make(map[SchemaIndex]*spec.Schema)
	walkFunc := func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil {
			return err
		}
		if _, ok := schemaFileNames[info.Name()]; !ok {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read schema file: %w", err)
		}
		schemas, err := parseOpenAPISchemas(content)
		if err != nil {
			return fmt.Errorf("parse schema file %s: %w", path, err)
		}
		for index, schema := range schemas {
			parsed[index] = schema
		}
		return nil
	}
	if err := filepath.Walk(dir, walkFunc); err != nil {
		return nil, fmt.Errorf("walk provider schemas dir %s: %w", dir, err)
	}

	return parsed, nil
}

func (s *SchemaStore) isLoadedProviderModuleLocked(name string) bool {
	for provider := range s.providerDigests {
		if CloudProviderModuleName(provider) == name {
			return true
		}
	}

	for _, bundle := range s.providerBundles {
		if CloudProviderModuleName(bundle.provider) == name {
			return true
		}
	}

	return false
}

// LoadProviderDir loads provider schemas from dir (an unpacked bundle root)
// into the store, replacing schemas previously loaded for this provider. A
// repeated call with the same digest is a no-op.
func (s *SchemaStore) LoadProviderDir(provider, digest, dir string) error {
	s.mu.RLock()
	loaded := digest != "" && s.providerDigests[provider] == digest
	s.mu.RUnlock()

	if loaded {
		return nil
	}

	parsed, err := parseProviderSchemas(dir)
	if err != nil {
		return err
	}

	indexes := make([]SchemaIndex, 0, len(parsed))
	for index := range parsed {
		indexes = append(indexes, index)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if digest != "" && s.providerDigests[provider] == digest {
		return nil
	}
	for _, index := range s.providerIndexes[provider] {
		delete(s.cache, index)
	}
	for index, schema := range parsed {
		s.cache[index] = schema
	}
	s.providerIndexes[provider] = indexes
	s.providerDigests[provider] = digest
	return nil
}

func (s *SchemaStore) LoadProviderBundleDir(provider, digest, dir string) error {
	key := filepath.Clean(dir)

	s.mu.RLock()
	bundle := s.providerBundles[key]
	loaded := bundle != nil && digest != "" && bundle.digest == digest

	s.mu.RUnlock()

	if loaded {
		return nil
	}

	parsed, err := parseProviderSchemas(dir)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if bundle := s.providerBundles[key]; bundle != nil && digest != "" && bundle.digest == digest {
		return nil
	}

	s.providerBundles[key] = &providerBundleSchemaCache{provider: provider, digest: digest, schemas: parsed}

	return nil
}

// patternErrorRe matches what go-openapi says about a value that does not match a schema pattern:
// the field, and then the regular expression itself. The " in body" half is present for some
// schemas and not others, so it is optional here.
var patternErrorRe = regexp.MustCompile(`^(.+?)(?: in body)? should match '(.+)'$`)

// readableSchemaError turns a go-openapi message into one an operator can act on.
//
// The pattern messages are the worst of them. A mistyped CIDR produces
//
//	internalNetworkCIDRs.0 in body should match '^(([0-9]|[1-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-5])\.){3}…'
//
// which states the rule exactly and communicates nothing: the reader has to decode a regular
// expression to find out that a prefix length is missing. The schemas carry x-examples for this
// reason, and showing one of them says the same thing in a form the reader can copy.
func readableSchemaError(err error, schema *spec.Schema) error {
	matches := patternErrorRe.FindStringSubmatch(err.Error())
	if matches == nil {
		return err
	}

	field := matches[1]
	example := schemaExampleFor(schema, field)
	if example == "" {
		return err
	}

	return fmt.Errorf("%s has the wrong form; it should look like %q", field, example)
}

// schemaExampleFor finds a value to show for a field, from the x-examples of the document or from
// the example on the property itself. The field path go-openapi reports carries array indices
// ("internalNetworkCIDRs.0"), which are dropped: the example belongs to the property.
func schemaExampleFor(schema *spec.Schema, field string) string {
	name := field
	if at := strings.LastIndex(name, "."); at >= 0 {
		if _, err := strconv.Atoi(name[at+1:]); err == nil {
			name = name[:at]
		}
	}
	name = name[strings.LastIndex(name, ".")+1:]

	examples, ok := schema.Extensions["x-examples"].([]any)
	if !ok || len(examples) == 0 {
		return ""
	}
	document, ok := examples[0].(map[string]any)
	if !ok {
		return ""
	}

	switch value := document[name].(type) {
	case string:
		return value
	case []any:
		if len(value) > 0 {
			if first, ok := value[0].(string); ok {
				return first
			}
		}
	}
	return ""
}

func openAPIValidate(dataObj *[]byte, schema *spec.Schema, options validateOptions) (bool, error) {
	validator := validate.NewSchemaValidator(schema, nil, "", strfmt.Default)

	var blank map[string]any

	if options.strictUnmarshal {
		err := yaml.UnmarshalStrict(*dataObj, &blank)
		if err != nil {
			return false, fmt.Errorf("openAPIValidate json unmarshal strict: %v", err)
		}
	} else {
		err := yaml.Unmarshal(*dataObj, &blank)
		if err != nil {
			return false, fmt.Errorf("openAPIValidate json unmarshal: %v", err)
		}
	}

	result := validator.Validate(blank)
	if !result.IsValid() {
		var allErrs *multierror.Error
		for _, err := range result.Errors {
			allErrs = multierror.Append(allErrs, readableSchemaError(err, schema))
		}

		return false, allErrs.ErrorOrNil()
	}

	if options.validateExtensions {
		if err := validateExtensions(*dataObj, *schema); err != nil {
			return false, err
		}
	}

	// Add default values from openAPISpec
	post.ApplyDefaults(result)
	*dataObj, _ = json.Marshal(result.Data())

	return true, nil
}

// ValidateDiscoveryData is called from module hooks, which have no context of their own, so it
// validates under context.Background(). Nothing it validates opens a deprecation-report scope.
func ValidateDiscoveryData(config *[]byte, paths []string, globalOptions *options.GlobalOptions, opts ...ValidateOption) (bool, error) {
	schemaStore := NewSchemaStore(globalOptions, paths...)

	_, err := schemaStore.Validate(context.Background(), config, opts...)
	if err != nil {
		return false, fmt.Errorf("Loading schema file: %v", err)
	}

	return true, nil
}

func applyOptions(opts ...ValidateOption) validateOptions {
	options := validateOptions{}
	for _, opt := range opts {
		opt(&options)
	}
	return options
}

func (s *SchemaStore) applyConversions(mc ModuleConfig) ([]byte, error) {
	ctx := context.Background()
	conversion := s.conversionsStore.Get(mc.GetName())
	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Starting conversion for module %s. Latest version: %d", mc.GetName(), conversion.LatestVersion()))
	var err error
	var conversed map[string]any
	if mc.Spec.Version < conversion.LatestVersion() {
		set := &mc.Spec.Settings
		unstructured, err := runtime.DefaultUnstructuredConverter.ToUnstructured(set)
		if err != nil {
			return []byte{}, fmt.Errorf("error converting to unstructured: %w", err)
		}
		_, conversed, err = conversion.ConvertToLatest(mc.Spec.Version, unstructured)
		if err != nil {
			return []byte{}, fmt.Errorf("error converting to unstructured: %w", err)
		}
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("conversion successfully applied for ModuleConfig %s", mc.GetName()))
	} else {
		return yaml.Marshal(mc.Spec.Settings)
	}

	doc, err := yaml.Marshal(conversed)
	return doc, err
}

// closestModuleName returns the known module name nearest to what was written, and only when it
// really is near: a module from a ModuleSource is legitimately unknown here, and suggesting a
// random name for one would be worse than saying nothing.
func (s *SchemaStore) closestModuleName(name string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	best, bestDistance := "", -1
	for candidate := range s.modulesCache {
		distance := moduleNameDistance(name, candidate)
		if bestDistance < 0 || distance < bestDistance {
			best, bestDistance = candidate, distance
		}
	}

	// Two edits: enough for a transposed or a dropped letter ("cni-cillium" for "cni-cilium"),
	// not enough to reach an unrelated module.
	if bestDistance < 0 || bestDistance > 2 {
		return "", false
	}
	return best, true
}

// moduleNameDistance is Levenshtein over two rows.
func moduleNameDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}
