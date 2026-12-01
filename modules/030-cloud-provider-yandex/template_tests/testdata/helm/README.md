# Frozen Helm output

`cluster.yaml` and `credentials.yaml` are the infrastructure cluster object and credentials Secret
the node-manager chart rendered before cluster rendering moved into node-controller, and
`inputs.yaml` records the values they were rendered from.

They are evidence of what Helm emitted, not an expected value to refresh, and the chart that
produced them is gone. Never edit a golden to match what the code outputs today: that turns the test
into a mirror of the code it is supposed to check. When a golden is genuinely in doubt, read the
deleted chart files out of history and re-render them by hand, as described in
`go_lib/machinetemplate/providertest/README.md`.

When the fixture in the test changes on purpose, rewrite the input record with:

```text
UPDATE_PARITY_INPUTS=1 go test ./template_tests/
```
