#!/usr/bin/env bash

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

# Deletes the Project <name> and creates its namespace again as soon as the API server lets it, the way
# a CI pipeline recreates an environment, <attempts> times. After every attempt the old Project has to
# be gone and the new namespace has to be a project of its own.
#
# Usage: recreate.sh <name> <attempts>

set -euo pipefail

name=$1
attempts=$2
port=18093

# The proxy has a deadline of its own: on a step timeout Chainsaw kills this script with SIGKILL, and the
# trap below does not run.
timeout 14m kubectl proxy --port="$port" >/dev/null 2>&1 &
proxy=$!
trap 'kill "$proxy" 2>/dev/null || true' EXIT
for _ in $(seq 1 30); do
  curl -s -o /dev/null "http://127.0.0.1:$port/api" && break
  sleep 1
done

# project_field prints a field of the Project <name>, or nothing when there is no such Project.
project_field() {
  kubectl get project "$1" --ignore-not-found -o jsonpath="{$2}"
}

# deployed_project prints the UID of the Project <name> once it is Deployed and not being deleted.
deployed_project() {
  local state deleting
  for _ in $(seq 1 "$2"); do
    state=$(project_field "$1" .status.state)
    deleting=$(project_field "$1" .metadata.deletionTimestamp)
    if [[ "$state" == Deployed && -z "$deleting" ]]; then
      project_field "$1" .metadata.uid
      return 0
    fi
    sleep 1
  done
  echo "the project $1 is not Deployed after $2 s" >&2
  return 1
}

existing=$(kubectl get ns "$name" --ignore-not-found -o name)
if [[ -z "$existing" ]]; then
  kubectl create ns "$name"
fi

work=$(mktemp -d)
trap 'kill "$proxy" 2>/dev/null || true; kill "${watcher:-}" 2>/dev/null || true; rm -rf "$work"' EXIT

hits=0
for attempt in $(seq 1 "$attempts"); do
  old=$(deployed_project "$name" 120)
  old_ns=$(kubectl get ns "$name" -o jsonpath='{.metadata.uid}')

  # The watch records the resourceVersion at which the old Project is deleted. The fix lets the
  # Project go about 100 ms after the old namespace, so a read after the create cannot tell a hit
  # of the window from a miss; the order of the resourceVersions can.
  events="$work/project-$attempt.events"
  timeout 200 kubectl get project "$name" --watch-only --output-watch-events \
    -o jsonpath='{.type} {.object.metadata.uid} {.object.metadata.resourceVersion}{"\n"}' >"$events" 2>/dev/null &
  watcher=$!
  sleep 2

  kubectl delete project "$name" --wait=false

  # The API server answers 409 while the old namespace exists; the first 201 is the new namespace.
  code=""
  body="$work/namespace-$attempt.json"
  for _ in $(seq 1 1200); do
    code=$(curl -s -o "$body" -w '%{http_code}' -X POST -H 'Content-Type: application/json' \
      --data "{\"apiVersion\":\"v1\",\"kind\":\"Namespace\",\"metadata\":{\"name\":\"$name\"}}" \
      "http://127.0.0.1:$port/api/v1/namespaces")
    [[ "$code" == 201 ]] && break
    sleep 0.05
  done
  if [[ "$code" != 201 ]]; then
    echo "attempt $attempt: the namespace was not created again, the last answer was HTTP $code" >&2
    exit 1
  fi
  new_ns=$(jq -r '.metadata.uid' "$body")
  created_rv=$(jq -r '.metadata.resourceVersion' "$body")

  current="$old"
  for _ in $(seq 1 120); do
    current=$(project_field "$name" .metadata.uid)
    [[ "$current" != "$old" ]] && break
    sleep 1
  done
  if [[ "$current" == "$old" ]]; then
    echo "attempt $attempt: the project $old is still there 120 s after its namespace was created again" >&2
    exit 1
  fi

  # The window was hit when the new namespace was created before the old Project was deleted.
  sleep 2
  kill "$watcher" 2>/dev/null || true
  deleted_rv=$(awk -v uid="$old" '$1 == "DELETED" && $2 == uid {print $3}' "$events" | tail -n 1)
  if [[ -z "$deleted_rv" ]]; then
    echo "attempt $attempt: the watch did not see the project $old deleted; events:" >&2
    cat "$events" >&2
    exit 1
  fi
  if (( created_rv < deleted_rv )); then
    hits=$((hits + 1))
    echo "attempt $attempt: hit, namespace created at resourceVersion $created_rv, project deleted at $deleted_rv"
  else
    echo "attempt $attempt: miss, namespace created at resourceVersion $created_rv, project deleted at $deleted_rv"
  fi

  new=$(deployed_project "$name" 120)
  label=$(kubectl get ns "$name" -o jsonpath='{.metadata.labels.projects\.deckhouse\.io/project}')
  if [[ "$label" != "$name" ]]; then
    echo "attempt $attempt: the namespace $new_ns does not belong to the project $new" >&2
    exit 1
  fi
  # The namespace of the new project must be the one created here: a namespace the controller deleted
  # and the new project created again would carry the project label all the same.
  live_ns=$(kubectl get ns "$name" -o jsonpath='{.metadata.uid}')
  if [[ "$live_ns" != "$new_ns" ]]; then
    echo "attempt $attempt: the namespace created here ($new_ns) was replaced by $live_ns" >&2
    exit 1
  fi
  echo "attempt $attempt: project $old -> $new, namespace $old_ns -> $new_ns"
done

echo "the namespace came back while the old project still existed in $hits of $attempts attempts"
if [[ "$hits" -eq 0 ]]; then
  echo "NOT PROVEN: no attempt hit the window between the old namespace being gone and the project losing its finalizer;" \
    "the unit tests TestDelete_LetsGoOfANamespaceCreatedAfterTheProjectWasDeleted and" \
    "TestAdopt_WaitsForTheDeletedProjectOfItsNameToGo guard the case" >&2
  exit 1
fi
