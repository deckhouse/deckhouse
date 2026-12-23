#!/usr/bin/python3

# Copyright 2026 Flant JSC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

import base64
import unittest
from pathlib import Path
from unittest import mock

from deckhouse import hook, tests
from deckhouse.tests import load_validation_webhook
from dotmap import DotMap

global_prefix = load_validation_webhook(Path(__file__).parent / "global_prefix.py")


def run(new, old=None, config="cloud: {prefix: demo}", name="global", cloud=True):
    def obj(prefix):
        return {"metadata": {"name": name}, "spec": {"settings": {"prefix": prefix} if prefix else {}}}

    request = {
        "operation": "DELETE" if new is None else "CREATE" if old is None else "UPDATE",
        "object": obj(new) if new is not None else None,
        "oldObject": obj(old) if old is not None else None,
    }
    snapshots = {}
    if config is not None:
        encoded = base64.b64encode(config.encode()).decode()
        snapshots["d8-cluster-configuration"] = [{"filterResult": {"configuration": encoded}}]
    ctx = DotMap({"review": {"request": request}, "snapshots": snapshots})
    with mock.patch.object(global_prefix, "CLOUD_CLUSTER", cloud):
        return hook.testrun(global_prefix.main, [ctx])


class TestGlobalPrefix(unittest.TestCase):
    def test_first_write_must_match_on_create_and_update(self):
        for old in (None, ""):
            with self.subTest(old=old):
                tests.assert_validation_allowed(self, run("demo", old), None)
                result = run("other", old).validations.data[0]
                self.assertFalse(result["allowed"])
                self.assertIn('ClusterConfiguration.cloud.prefix "demo"', result["message"])

    def test_double_encoded_cluster_configuration(self):
        config = base64.b64encode(b"cloud: {prefix: demo}").decode()
        tests.assert_validation_allowed(self, run("demo", config=config), None)
        result = run("other", config=config).validations.data[0]
        self.assertFalse(result["allowed"])
        self.assertIn('ClusterConfiguration.cloud.prefix "demo"', result["message"])

    def test_prefix_compared_as_text(self):
        for prefix in ("2020-01-01", "0", "false"):
            with self.subTest(prefix=prefix):
                config = f"cloud: {{prefix: {prefix}}}"
                tests.assert_validation_allowed(self, run(prefix, config=config), None)
                self.assertFalse(run("other", config=config).validations.data[0]["allowed"])

    def test_no_legacy_prefix(self):
        for config in ("cloud: {provider: DVP}", "cloud: {prefix: ''}"):
            with self.subTest(config=config):
                tests.assert_validation_allowed(self, run("demo", config=config), None)

    def test_cloud_requires_readable_config_for_first_write_and_removal(self):
        for config in (None, "", "cloud: [", "cloud: invalid", "cloud: {prefix: []}", "invalid base64"):
            with self.subTest(config=config):
                for new, old in (("demo", None), ("demo", ""), ("", "demo"), (None, "demo")):
                    tests.assert_validation_deny(
                        self, run(new, old, config),
                        "Cannot verify global.prefix against the d8-cluster-configuration Secret.",
                    )
                tests.assert_validation_allowed(self, run("demo", "demo", config), None)
                tests.assert_validation_allowed(self, run(None, "", config), None)

    def test_cloud_cannot_drop_the_last_prefix_or_switch_to_another(self):
        for new in ("", None):
            with self.subTest(new=new):
                tests.assert_validation_allowed(self, run(new, "demo"), None)
                for config in ("cloud: {provider: DVP}", "cloud: {prefix: other}"):
                    result = run(new, "demo", config).validations.data[0]
                    self.assertFalse(result["allowed"])
                    self.assertIn("ClusterConfiguration.cloud.prefix", result["message"])
        # Clearing is safe while the legacy prefix matches. A different first write is still denied.
        self.assertFalse(run("other", "").validations.data[0]["allowed"])

    def test_non_cloud_does_not_require_cluster_configuration(self):
        for config in (None, "clusterType: Static"):
            with self.subTest(config=config):
                for new, old in (("demo", None), ("", "demo"), (None, "demo")):
                    tests.assert_validation_allowed(self, run(new, old, config, cloud=False), None)
                self.assertFalse(run("other", "demo", config, cloud=False).validations.data[0]["allowed"])

    def test_existing_prefix_cannot_change_even_after_migration(self):
        result = run("other", "demo", config=None).validations.data[0]
        self.assertFalse(result["allowed"])
        self.assertIn("global.prefix is immutable", result["message"])

    def test_unrelated_updates(self):
        tests.assert_validation_allowed(self, run("other", "other"), None)
        tests.assert_validation_allowed(self, run("other", name="unrelated"), None)
        tests.assert_validation_allowed(self, run(None, "other", name="unrelated"), None)
        tests.assert_validation_allowed(self, run(""), None)


if __name__ == "__main__":
    unittest.main()
