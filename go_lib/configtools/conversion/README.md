# Settings conversions for Module v2 and Application

A package ships one file per settings schema change in `openapi/conversions`.
Versions start at 2 and must be consecutive. For example, `v2.yaml` can rename
a setting in both directions.

```yaml
version: 2
conversions:
  up:
    - .replicas = .count
    - del(.count)
  down:
    - .count = .replicas
    - del(.replicas)
description:
  en: Rename count to replicas.
```

Both lists must contain at least one jq expression. Use `'.'` for an explicit
identity transformation. Each list runs in declaration order. To convert from
v3 to v1, the converter runs v3's `down` followed by v2's `down`.

Existing files with a list directly under `conversions` remain upgrade-only.
A downgrade fails if any required step has no `down`. In the
`status.packageSchemas.settingsConversions` field of `ModulePackageVersion`
and `ApplicationPackageVersion`, each entry
contains either the deprecated `expr` field for legacy lists or both `up` and
`down` for directional conversions. Only the CRD field is deprecated.
Use the newer package's chain for downgrades. The converter does not write
the result back to the Module or Application.

## Testing

In `openapi/conversions/conversions_test.go`, test each direction separately.
The expected version 0 selects the latest settings schema.

```go
func TestRename(t *testing.T) {
    if err := conversion.TestConvert("count: 2", "replicas: 2", ".", 1, 2); err != nil {
        t.Fatal(err)
    }
    if err := conversion.TestConvert("replicas: 2", "count: 2", ".", 2, 1); err != nil {
        t.Fatal(err)
    }
}
```
