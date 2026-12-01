# providertest

Test kits a cloud-provider module runs against the files it ships. Each mechanism has its own package, its own `Suite` and its own `Run`: a provider developer who edits one file runs the tests for exactly that file.

| Package | Files under test | `Run` checks |
|---|---|---|
| `capitemplate` | `capi/template.yaml`, InstanceClass CRD, `templates/registration.yaml` | `gvk-matches-registration`, `rollout-fields-resolve-in-the-config`, `no-rollout-means-no-change-to-the-object`, `every-field-is-classified`, `rollout-fields-change-the-object` |
| `capicluster` | `capi/cluster.yaml`, `capi/credentials.yaml` | `cluster-renders`, `credentials-render` (skipped when the module ships no credentials) |
| `mcm` | `cloud-instance-manager/machine-class.yaml` and `.checksum` | `checksum is a pure function of its inputs` |
| `migration` | the frozen output in `testdata/v1` and `testdata/helm` | v1 and Helm parity, see below |

Shared by all of them:

- `fixture`: `Module` (provider name and module directory, `..` by default), `Data` (a representative InstanceClass and provider config), the fixed inputs (`Zone`, `NodeGroup`, `ClusterUUID`, `PodSubnet`) and the spec helpers (`DeepCopy`, `Mutate`, `SetPath`, `DeletePath`, `Nested*`);
- `crdschema`: reads an InstanceClass CRD (`Fields`, `Required`, `MinimalSpec`, `ZeroedSpec`, ...).

Nothing here names a provider. Editing a provider template never needs a change in node-controller. What only node-controller uses (the generation snapshot annotations, the event formatting) lives in node-controller, whose envtest runs the controller against a synthetic provider and reads no file of a provider module, so a module can move out of this repository without touching it.

## Provider module layout

```text
template_tests/
  fixture_test.go        shared test input of the provider: fixture.Data, or the render context and checksum values of an mcm provider
  capi_template_test.go  capitemplate.Run and edge cases that render capi/template.yaml
  capi_cluster_test.go   capicluster.Run and cluster edge cases
  mcm_test.go            mcm.Run and MachineClass tests
  migration_test.go      migration.RunTemplate / RunCluster and v1-vs-v2 edge cases
  testdata/{helm,v1}
```

A provider keeps only the files for the mechanisms it ships: aws, azure and gcp have `fixture_test.go` and `mcm_test.go` only.

## Usage

```go
func yandexTemplateSuite() capitemplate.Suite {
	return capitemplate.Suite{
		Module: fixture.Module{Provider: "yandex"},
		Data:   yandexData(),
	}
}

func TestCAPITemplate(t *testing.T) {
	capitemplate.Run(t, yandexTemplateSuite())
}
```

`capitemplate.Suite` fields:

| Field | Meaning | Default |
|---|---|---|
| `Module` | Provider name and module root | `Provider` required, `Dir` is `..` |
| `Data` | `ProviderConfig` (the provider subtree of the `d8-node-manager-cloud-provider` Secret) and `InstanceClass` (a spec every field of the template reads) | required |
| `ContractPath` | v2 contract | `capi/template.yaml` |
| `CRDPath` | InstanceClass CRD | `crds/instance_class.yaml`, then `candi/openapi/instance_class.yaml` |
| `RegistrationPath` | Registration Secret template | `templates/registration.yaml` |
| `NotInMachineTemplate` | CRD fields that no MachineTemplate renders, with the reason | empty |
| `RolloutWithoutRenderChange` | rollout fields that recreate machines without changing the object, with the reason | empty |

`capicluster.Suite`: `Module`, `Ref` (kind and API version the contract must render), `ClusterName` (defaults to the provider), `Prefix`, `ControlPlane` (defaults to one `192.0.2.10:6443` endpoint) and `ProviderConfig`.

`mcm.Suite`: `Module`, `TemplatePath`, `ChecksumPath` (default `cloud-instance-manager/machine-class.{yaml,checksum}`) and `ChecksumValues`, the cloud-provider tree the checksum template reads (aws `imdsv2` is the example).

Every `Run` fails when the module ships none of its files, so a wrong `Module` is reported at once instead of passing silently.

## Provider-specific cases

Keep them as sibling tests next to the mechanism they test, built on the same suite. `capitemplate.Suite` exports `Contract` and `Render`, `capicluster.Suite` exports `Render` and `RenderWith`, `mcm.Suite` exports `RenderTemplate`, `ChecksumTemplate`, `AssertRenderedMachineClass`, `BuildChecksumElement` and `ExpectedChecksum`. They read and render exactly what `Run` reads and renders.

## The migration layer

`migration` is the evidence that moving a provider from the legacy renderers to the v2 contract changed no machine and no cluster object. It is temporary: once a provider has no v1 left to answer to, its `migration_test.go`, `testdata/v1` and `testdata/helm` are deleted together and nothing else changes.

`migration.TemplateSuite{Current, LegacyDir, RolloutExceptions, PostV1Fields, ManualRolloutIDIgnoredByV1}` compares the contract (`Current` is the provider's `capitemplate.Suite`) with the archived v1 machine template and checksum:

- `render-parity`, `render-parity-on-edge-specs`;
- `rollout-parity`, `rollout-parity-against-crd`, `config-rollout-parity`, `config-render-parity`, `config-fixture-covers-the-axis`;
- `post-v1-fields-are-real`, `manual-rollout-id-parity`.

| Field | Meaning |
|---|---|
| `RolloutExceptions` | `<field>/<mutation>` cases where v1 and v2 deliberately disagree, with the reason |
| `PostV1Fields` | contract parts that did not exist when the v1 snapshot was taken, keyed `instanceClass.<path>`, `provider.<path>` or `rendered.<path>`, with the reason |
| `ManualRolloutIDIgnoredByV1` | the v1 checksum never read `manualRolloutID` |

`testdata/v1/{machine-template.yaml,instance-class.checksum}` are the byte output of the legacy renderers for the fixture, taken before the module moved to CAPI v2. They are a frozen reference, not a snapshot to refresh: regenerate them only by running the legacy renderer at the commit where the module still had it, and only when the fixture changes for a reason.

`migration.ClusterSuite{Current, ModulePath, TestdataDir, AdjustGolden}` (`Current` is the provider's `capicluster.Suite`) compares `capi/cluster.yaml` and `capi/credentials.yaml` with the goldens in `testdata/helm`: `render-matches-golden`, `credentials-match-golden`, `inputs-are-pinned`. The goldens are the objects the node-manager Helm chart rendered before rendering moved into node-controller. They are evidence of what Helm emitted, not an expected value to refresh. When a golden is genuinely in doubt, read the deleted files out of history:

```text
git log --diff-filter=D -- modules/040-node-manager/templates/capi_cluster.yaml
git show <that commit>^:<module>/capi/cluster.yaml
```

Each provider's `inputs.yaml` records the values its golden was rendered from, and `inputs-are-pinned` compares it with the fixture on every run. When the fixture changes on purpose, rewrite the records with:

```text
UPDATE_PARITY_INPUTS=1 go test ./template_tests/
```

`AdjustGolden` patches the expected object where the golden and the contract differ on purpose, and must stay next to the provider it belongs to: `huaweicloud/cluster.yaml` holds `spec: null`, as Helm emitted it, while the contract renders `spec: {}` so node-controller can write the live `controlPlaneEndpoint` into it.

## Using the kits from an external module

A provider module outside this repository depends on the module by version, or replaces it for a local checkout:

```text
require github.com/deckhouse/deckhouse/go_lib/machinetemplate v0.0.0-<date>-<hash>
replace github.com/deckhouse/deckhouse/go_lib/machinetemplate => /path/to/deckhouse/go_lib/machinetemplate
```

A module that has no Go module at its root runs the test from the Go module it already has, for example `pkg` or `hooks/go`, and points `Module.Dir` at the module root.
