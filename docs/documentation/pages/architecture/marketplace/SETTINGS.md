---
title: Application settings
permalink: en/architecture/marketplace/settings.html
description: "Settings and values schemas of an Application package: validation, defaults, CEL rules, grantable resources, immutable fields, and web interface form extensions."
---

The user configures an [application instance](../../glossary.html#application-instance) in the [`spec.settings`](../../reference/api/cr.html#application-v1alpha1-spec-settings) field of the Application resource. The [package](../../glossary.html#marketplace-package) describes the allowed settings with an OpenAPI schema. Deckhouse Platform validates the settings against this schema, applies default values, and passes the result to templates and [hooks](../../glossary.html#module-hook). The Deckhouse web UI builds the application settings form from the same schema.

## Schema files

The `openapi/` directory of the package contains two schemas:

- `settings.yaml` contains the schema of `Application.spec.settings` and the English settings form texts.
- `settings.ru.yaml` contains optional Russian translations of the form texts.
- `values.yaml`: Schema of the full set of values available to templates as `.Values`, including internal values set by hooks. In this schema, the package also lists the kinds of [orphan resources](lifecycle.html#orphan-resources) that Deckhouse Platform deletes together with the application.
- `doc-ru-settings.yaml`: Russian descriptions of the settings. The `d8 package verify` command requires a `doc-ru-<NAME>.yaml` file for every schema file except `values.yaml`.

The settings are located at the root of the values, so the values schema must declare them too. To include all settings in the values schema without duplicating them, add the `x-extend` extension to `openapi/values.yaml`. Without it, the values fail the validation when a hook changes them.

Example `openapi/values.yaml`:

```yaml
x-extend:
  schema: settings.yaml
type: object
properties:
  internal:
    type: object
    default: {}
    properties:
      adminPassword:
        type: string
```

When Deckhouse Platform scans a repository, it publishes both schemas in the [`status.packageSchemas`](../../reference/api/cr.html#applicationpackageversion-v1alpha1-status-packageschemas) field of the ApplicationPackageVersion resource. The web interface and the Application validating webhook use the published schemas. Only standard OpenAPI keywords and the `x-deckhouse-*` extensions described on this page are published. Other `x-*` extensions are removed from the published schema.

## How Deckhouse Platform builds values

Deckhouse Platform builds values from the following sources, in the order listed:

1. Default values from `openapi/settings.yaml`.
2. Project defaults for fields with the [`x-deckhouse-grantable-resource`](#defaulting-a-grantable-cluster-wide-resource-value) extension.
3. User settings from `Application.spec.settings`. They override the values from the previous sources.
4. Default values from `openapi/values.yaml` for the fields that are still not set.
5. Values set by hooks.

Templates get the result as `.Values`. The effective settings (sources 1–3) are also available to templates as `.Application.Settings`. After the settings are applied successfully, Deckhouse Platform saves the effective settings in the [`status.lastAppliedConfiguration`](../../reference/api/cr.html#application-v1alpha1-status-lastappliedconfiguration) field of the Application.

## Validation

### Undeclared fields

Deckhouse Platform adds `additionalProperties: false` to every object of both schemas that doesn't define `additionalProperties` explicitly. As a result, a setting or a value that is not declared in the schema is rejected.

To allow arbitrary keys in an object, for example, in a map of labels, define `additionalProperties` explicitly:

```yaml
type: object
properties:
  podLabels:
    type: object
    additionalProperties:
      type: string
```

{% alert level="warning" %}
Fields declared only inside `oneOf`, `anyOf`, or `allOf` branches are also rejected. Declare every field of an object in its `properties`, and use the branches only to restrict combinations of values.
{% endalert %}

### When settings are validated

| When | What Deckhouse Platform checks | Result of a failed check |
|---|---|---|
| An Application is created or changed | The settings schema published in ApplicationPackageVersion, including CEL rules that don't reference `oldSelf`, and fields with `x-deckhouse-immutable` | The request is rejected |
| The settings of an installed application are changed (`spec.packageVersion` matches the installed version) | Additionally: CEL rules that reference `oldSelf`, availability of [grantable resources](../../glossary.html#grantable-resource), and the [settings validation hook](hooks.html#settings-validation-hook) | The request is rejected |
| Deckhouse Platform applies the settings | The same as in the previous row | The settings are not applied, the error is reported in the Application conditions |
| A [hook](../../glossary.html#module-hook) changes values | The `openapi/values.yaml` schema, including CEL rules | The hook fails |

### CEL rules

Both schemas support the `x-deckhouse-validations` extension with rules in the Common Expression Language (CEL). The syntax and the semantics are the same as in [module schemas](../module-development/structure/#validations-with-x-deckhouse-validations): a rule consists of `expression` and `message`, the value at the current level is available as `self`, and the previous value is available as `oldSelf`.

Example `openapi/settings.yaml` with a rule that checks two fields together:

```yaml
type: object
properties:
  replicas:
    type: integer
    default: 1
  maxReplicas:
    type: integer
    default: 3
x-deckhouse-validations:
  - expression: "self.replicas <= self.maxReplicas"
    message: "replicas must not exceed maxReplicas"
```

Rules that reference `oldSelf` compare the new settings with the previously applied ones. Such rules are checked only when the settings of an installed application change: they are skipped on installation and when `spec.packageVersion` changes. To forbid changing a field after installation, use [`x-deckhouse-immutable`](#immutable-fields), which is checked on every update.

### Defaulting a grantable cluster-wide resource value

A `settings` field of type `string` can be bound to a grantable cluster-wide resource managed by the [`multitenancy-manager`](/modules/multitenancy-manager/) (for example, a StorageClass).

When the field is bound and the user leaves it empty, the resource name configured as the project default is injected into `values`. When the user provides a value, it is checked against the resources available to the project. A value that is not in this list is rejected.

To bind the field to a cluster-wide resource, add the `x-deckhouse-grantable-resource` extension and specify the name of the resource available to the project through a grant (`AvailableClusterResource` or `GrantableClusterResourceDefinition`), for example, `storageclasses`.

{% alert level="info" %}
The resource group, version, and kind (GVK) are defined by the grant. You do not need to specify them in `openapi/settings.yaml`.
{% endalert %}

Example `openapi/settings.yaml` with `x-deckhouse-grantable-resource`:

```yaml
type: object
properties:
  storageClass:
    type: string
    x-deckhouse-grantable-resource: storageclasses
  postgres:
    type: object
    properties:
      storageClass:
        type: string
        x-deckhouse-grantable-resource: postgresclasses
```

Behavior:

- The default is resolved per project from the AvailableClusterResource in the Application's namespace, so different projects can receive different defaults.
- An explicitly specified user value has higher priority than the project default.
- If the custom resource definition (CRD) is absent, no catalog exists for the project, or the catalog has no default value, the field remains unchanged. No value is injected or validated.

### Immutable fields

Some settings should not be changed after the application configuration is applied. For example, changing a `storageClass` after volumes have been created either has no effect or can cause application failures. To prevent changes to the value of such a field after the application configuration has been successfully applied, add the `x-deckhouse-immutable: true` extension to it.

Example `openapi/settings.yaml` with `x-deckhouse-immutable`:

```yaml
type: object
properties:
  storageClass:
    type: string
    default: default
    x-deckhouse-immutable: true
  postgres:
    type: object
    properties:
      storageClass:
        type: string
        x-deckhouse-immutable: true
      volumeSize:
        type: string
```

Behavior:

- The extension is effective only when set to `true`. Any other value is ignored.
- When `x-deckhouse-immutable` is added to an object, the entire object becomes immutable. After the application configuration has been successfully applied for the first time, changing any nested field is rejected, even if `x-deckhouse-immutable` is not set on that field. Set the extension on an object only when the entire object must be immutable. To make only one field immutable, add `x-deckhouse-immutable` directly to it, as with `postgres.storageClass` in the example above. In this case, the restriction does not apply to `postgres.volumeSize`, and its value can be changed.
- If an update changes an immutable value, the validating webhook rejects it and reports the field name.
- In the web interface, the value of a field with the extension can be set when installing the application. In the edit form of an installed application, the field is read-only.
- Comparison uses the configuration that was actually applied, after schema defaults are applied. Therefore, a field with the extension can be omitted from the manifest only if its `default` matches the value that has already been applied. If there is no default value or it differs from the applied value, the change is rejected.
- The extension doesn't apply to array elements and map entries that an update adds: a new element has no previous value to compare with.

{% alert level="info" %}
If an entire object is removed from the manifest, default values are not applied to its nested fields. Therefore, removing an object that contains fields using `x-deckhouse-immutable` can cause frozen values to be lost and is rejected.
{% endalert %}

## Web interface form

The web interface builds the application settings form from `openapi/settings.yaml`. The following extensions control how fields are displayed:

| Extension | Value | Effect |
|---|---|---|
| `x-deckhouse-ui-label` | String | Field label |
| `x-deckhouse-ui-description` | String | Field description |
| `x-deckhouse-ui-hint` | String | Input hint |
| `x-deckhouse-ui-options` | List of objects with `value` and `label` fields | Labels for `enum` values |
| `x-deckhouse-ui-order` | Integer | Display order of the field. Fields with lower values are shown first |
| `x-deckhouse-ui-group` | String | The field is shown in the root-level group with this name. The path of the field in the settings doesn't change |
| `x-deckhouse-ui-advanced` | `true` | The field is hidden behind the advanced settings toggle. The extension is taken into account only for top-level fields |
| `x-deckhouse-ui-validation-message` | String | The message shown under the field instead of the schema validation error, for example, instead of a regular expression that the value doesn't match |
| `x-deckhouse-ui-resource-name` | Object with the `apiVersion` and `kind` fields and an optional `labelSelector` field | For a field of type `string`: a drop-down list with the names of resources of the specified kind from the application namespace. `labelSelector` is a standard Kubernetes label selector that narrows the list |
| `x-deckhouse-ui-text-area` | `true` | For a field of type `string`: a multi-line text field instead of a single-line one. See ["Multi-line and masked fields"](#multi-line-and-masked-fields) |
| `x-deckhouse-ui-secure-field` | `true` | For a field of type `string`, `integer`, or `number`: the input is masked like a password. The value is stored in the settings as is. See ["Multi-line and masked fields"](#multi-line-and-masked-fields) |
| `x-deckhouse-ui-sizing-memory` | Object with the `defaultUnit` field | For a field of type `integer` that stores a memory size in bytes: the size is entered with a unit, for example, `512Mi`. See ["Memory size fields"](#memory-size-fields) |
| `x-deckhouse-enum-switch-settings` | List, declared on a `oneOf` branch | Confirmation dialogs shown before switching to another branch. See [the next section](#confirmation-before-switching-a-mode) |

Example `openapi/settings.yaml` with form extensions:

```yaml
type: object
properties:
  replicas:
    type: integer
    default: 1
    x-deckhouse-ui-order: 10
  domain:
    type: string
    pattern: '^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$'
    x-deckhouse-ui-order: 20
    x-deckhouse-ui-validation-message: "Enter a domain name, for example, app.example.com."
  tlsSecretName:
    type: string
    x-deckhouse-ui-group: TLS
    x-deckhouse-ui-resource-name:
      apiVersion: v1
      kind: Secret
      labelSelector:
        matchLabels:
          example.com/tls: "true"
  logLevel:
    type: string
    enum: [Info, Debug]
    default: Info
    x-deckhouse-ui-advanced: true
```

### Settings translations

English is the default language. Define the texts in `openapi/settings.yaml`.

```yaml
type: object
properties:
  profile:
    type: string
    enum: [Basic, Pro]
    x-deckhouse-ui-label: Profile
    x-deckhouse-ui-hint: Choose a profile
    x-deckhouse-ui-options:
      - value: Basic
        label: Basic
      - value: Pro
        label: Advanced
```

Place the Russian translations in `openapi/settings.ru.yaml` alongside the schema. Repeat the paths to the translated fields using `properties` and `items`. For each translated `enum` option, preserve the value and type of `value`. The order can differ.

```yaml
properties:
  profile:
    x-deckhouse-ui-label: Профиль
    x-deckhouse-ui-hint: Выберите профиль
    x-deckhouse-ui-options:
      - value: Pro
        label: Расширенный
      - value: Basic
        label: Базовый
```

You can translate a subset of fields. The remaining fields keep their English texts. The controller skips the entire translation file if it changes schema constraints or contains blank texts, duplicate options, or unknown options.

When loading metadata, the controller sets the `packages.deckhouse.io/translated: "true"` label on the ApplicationPackageVersion if the image contains an `openapi/settings.<language>.yaml` file. The label indicates file presence only. The controller validates `settings.ru.yaml` separately for publication in Console.

At startup and every five minutes thereafter, the controller checks whether the `console` module is enabled. Once the module is enabled and the `d8-console` namespace is available, the controller queues versions labeled `packages.deckhouse.io/translated: "true"` for reconciliation. It queues them again when it detects that the module has been disabled and re-enabled.

For each translated version, the controller publishes the text pairs in a separate `console-schema-*` ConfigMap in the `d8-console` namespace. All authenticated users can read these texts. Keep sensitive data out of them.

Editing or deleting the ConfigMap does not trigger reconciliation of the ApplicationPackageVersion. The next reconciliation restores the ConfigMap contents or recreates the missing ConfigMap.

### Confirmation before switching a mode

Some settings switches can't be reverted without data loss, for example, switching the storage of an application from an in-cluster one to an external one. To make the web interface ask for a confirmation before such a switch, add the `x-deckhouse-enum-switch-settings` extension to a `oneOf` branch. The confirmation is shown when the branch discriminator (the field whose `enum` value selects the branch) changes from a value of this branch to one of the target values.

Each list item contains the following fields:

- `to`: Target discriminator values the confirmation applies to. The values are compared as strings, so boolean discriminators are specified as `"true"` and `"false"`.
- `impact`: Severity of the switch: `info` (default), `warning`, or `destructive`. The web interface applies a `destructive` switch only after an explicit acknowledgement and records it in the `applications.deckhouse.io/allow-destructive-settings-switch` annotation of the Application.
- `messages`: Dialog text in Markdown by language code (`en`, `ru`).

Example `openapi/settings.yaml` with `x-deckhouse-enum-switch-settings`:

```yaml
type: object
properties:
  storage:
    type: object
    default: {}
    properties:
      mode:
        type: string
        enum: [Internal, External]
        default: Internal
      size:
        type: string
      url:
        type: string
    oneOf:
      - properties:
          mode:
            enum: [Internal]
        x-deckhouse-enum-switch-settings:
          - to: [External]
            impact: destructive
            messages:
              en: "Switching to external storage **deletes the data** stored in the cluster."
              ru: "<RU_MESSAGE>"
      - properties:
          mode:
            enum: [External]
        required: [url]
```

### Multi-line and masked fields

The `x-deckhouse-ui-text-area` and `x-deckhouse-ui-secure-field` extensions change only how the web interface shows the input of a field:

- `x-deckhouse-ui-text-area: true`: A field of type `string` is shown as a multi-line text field, for example, for a configuration fragment or a certificate.
- `x-deckhouse-ui-secure-field: true`: The input of a field of type `string`, `integer`, or `number` is masked like a password.

A field of type `string` with both extensions is a multi-line text field with masked input. Fields with `enum` ignore both extensions. The extensions take effect only with the boolean `true` value. If the value is a string, for example, `"true"`, Deckhouse Platform can't load the [package](../../glossary.html#marketplace-package) version.

Example `openapi/settings.yaml` with `x-deckhouse-ui-text-area` and `x-deckhouse-ui-secure-field`:

```yaml
type: object
properties:
  adminPassword:
    type: string
    minLength: 12
    x-deckhouse-ui-secure-field: true
  guestPin:
    type: integer
    minimum: 100000
    maximum: 999999
    x-deckhouse-ui-secure-field: true
  welcomeMessage:
    type: string
    x-deckhouse-ui-text-area: true
  sshPrivateKey:
    type: string
    x-deckhouse-ui-text-area: true
    x-deckhouse-ui-secure-field: true
```

{% alert level="warning" %}
The `x-deckhouse-ui-secure-field` extension doesn't protect the value. The value is stored in the `spec.settings` field of the Application as is and is available to everyone who can read the Application. To pass a secret, let the user create a Secret and select it in the form with the `x-deckhouse-ui-resource-name` extension.
{% endalert %}

### Memory size fields

To let the user enter a memory size with a unit, for example, a cache limit, add the `x-deckhouse-ui-sizing-memory` extension to the field. The field must be of type `integer` and store the size in bytes. The `default`, `minimum`, and `maximum` values of the field are specified in bytes too.

The extension value is an object with the `defaultUnit` field. This field sets the unit in which the web interface shows the value when the form is opened: `Ki`, `Mi`, `Gi`, or `Ti`. These are the binary suffixes that Kubernetes uses for resource quantities: 1 Ki is 1024 bytes. If the extension value is not an object, for example, `x-deckhouse-ui-sizing-memory: Mi`, Deckhouse Platform can't load the package version.

The field works as follows:

- The user enters a size with a suffix, for example, `512Mi` or `2Gi`. A number without a suffix is a number of bytes. The web interface saves the size to the settings in bytes: `512Mi` becomes `536870912`. Fractional bytes are rounded.
- When the form is opened, the field shows the value in `defaultUnit` if the value is a whole number in this unit. Otherwise, the field shows the value in the largest unit in which it is a whole number: for example, with `defaultUnit: Gi`, `1610612736` is shown as `1536Mi`. A value that is not a multiple of 1024 is shown in bytes.
- For fields of other types, fields with `enum`, and `defaultUnit` values not listed above, the extension is ignored, and the field is shown as a regular number field.

Example `openapi/settings.yaml` with `x-deckhouse-ui-sizing-memory`:

```yaml
type: object
properties:
  cache:
    type: object
    default: {}
    properties:
      maxMemory:
        type: integer
        default: 536870912
        minimum: 67108864
        x-deckhouse-ui-sizing-memory:
          defaultUnit: Mi
```

In the templates, the size is a number. Print it with the `int64` function: otherwise, a large number is printed in exponential notation, for example, `1.073741824e+09`:

{% raw %}

```yaml
env:
  - name: CACHE_MAX_MEMORY
    value: "{{ .Values.cache.maxMemory | int64 }}"
```

{% endraw %}
