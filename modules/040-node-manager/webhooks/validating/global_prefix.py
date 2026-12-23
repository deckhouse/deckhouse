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
from typing import Optional

import yaml
from dotmap import DotMap

# Set by the chart so a missing Secret snapshot cannot hide a cloud cluster.
CLOUD_CLUSTER = False


def _prefix(obj):
    spec = (obj or {}).get("spec") or {}
    return (spec.get("settings") or {}).get("prefix")


def _cluster_prefix(ctx):
    snapshots = ctx.snapshots.get("d8-cluster-configuration", [])
    if not snapshots:
        raise ValueError("missing d8-cluster-configuration")

    encoded = snapshots[0].filterResult.get("configuration")
    if not encoded:
        raise ValueError("missing cluster-configuration.yaml")
    # Keep scalars as strings: a valid prefix like 2020-01-01 is not a date.
    config = yaml.load(base64.b64decode(encoded, validate=True), Loader=yaml.BaseLoader)
    # Like node-controller, accept the double-encoded Secret from older installations.
    if isinstance(config, str):
        config = yaml.load(base64.b64decode(config, validate=True), Loader=yaml.BaseLoader)
    if not isinstance(config, dict) or not isinstance(config.get("cloud", {}), dict):
        raise ValueError("invalid ClusterConfiguration")
    prefix = config.get("cloud", {}).get("prefix", "")
    if not isinstance(prefix, str):
        raise ValueError("invalid cloud.prefix")
    return prefix


def validate(ctx: DotMap) -> tuple[Optional[str], bool]:
    request = ctx.review.request
    old = request.get("oldObject")
    new = request.get("object")
    if (new or old).metadata.name != "global":
        return None, True

    old_prefix = _prefix(old)
    new_prefix = _prefix(new)
    if new_prefix == old_prefix:
        return None, True

    if old_prefix and new_prefix:
        return (
            'global.prefix is immutable: it names existing cloud infrastructure. '
            f'Changing it from "{old_prefix}" to "{new_prefix}" would recreate all cloud '
            'nodes and rename base infrastructure on the next converge.',
            False,
        )

    if not CLOUD_CLUSTER:
        return None, True

    try:
        cluster_prefix = _cluster_prefix(ctx)
    except (ValueError, yaml.YAMLError):
        return "Cannot verify global.prefix against the d8-cluster-configuration Secret.", False

    # A downgrade can remove the field or the entire object only with the same fallback.
    if not new_prefix:
        if cluster_prefix != old_prefix:
            return (
                'Cannot remove global.prefix or delete global unless '
                f'ClusterConfiguration.cloud.prefix is set to "{old_prefix}".',
                False,
            )
        return None, True

    if cluster_prefix and cluster_prefix != new_prefix:
        return (
            f'global.prefix "{new_prefix}" must match ClusterConfiguration.cloud.prefix '
            f'"{cluster_prefix}" when migrating existing cloud infrastructure.',
            False,
        )
    return None, True
