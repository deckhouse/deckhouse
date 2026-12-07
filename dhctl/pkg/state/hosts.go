// Copyright 2025 Flant JSC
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

package state

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	sshconfig "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/config"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/session"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
)

const (
	MasterHostsCacheKey          = "cluster-hosts"
	StaticBootstrapStateCacheKey = "static-bootstrap-state"
)

type StaticBootstrapState struct {
	FirstMaster  string   `json:"firstMaster,omitempty"`
	TouchedHosts []string `json:"touchedHosts"`
}

func SaveMasterHosts(ctx context.Context, cache Cache, hosts map[string]string) error {
	return cache.SaveStruct(ctx, MasterHostsCacheKey, hosts)
}

func SaveMasterHostsToCache(ctx context.Context, cache Cache, hosts map[string]string) {
	if err := SaveMasterHosts(ctx, cache, hosts); err != nil {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Cannot save ssh hosts %v", err))
	}
}

func GetMasterHostsIPs(ctx context.Context, cache Cache) ([]session.Host, error) {
	inCache, err := cache.InCache(ctx, MasterHostsCacheKey)
	if err != nil {
		return nil, err
	}

	if !inCache {
		return make([]session.Host, 0), nil
	}
	var hosts map[string]string
	err = cache.LoadStruct(ctx, MasterHostsCacheKey, &hosts)
	if err != nil {
		return nil, err
	}
	mastersIPs := make([]session.Host, 0, len(hosts))
	for name, ip := range hosts {
		mastersIPs = append(mastersIPs, session.Host{Host: ip, Name: name})
	}

	sort.Sort(session.SortByName(mastersIPs))

	return mastersIPs, nil
}

func GetMasterHosts(ctx context.Context, cache Cache) ([]sshconfig.Host, error) {
	hosts, err := GetMasterHostsIPs(ctx, cache)
	if err != nil {
		return nil, err
	}

	hostsToReturn := make([]sshconfig.Host, 0, len(hosts))
	for _, h := range hosts {
		hostsToReturn = append(hostsToReturn, sshconfig.Host{Host: h.Host})
	}

	return hostsToReturn, nil
}

func LoadStaticBootstrapState(ctx context.Context, cache Cache) (StaticBootstrapState, bool, error) {
	if cache == nil {
		return StaticBootstrapState{}, false, nil
	}

	inCache, err := cache.InCache(ctx, StaticBootstrapStateCacheKey)
	if err != nil {
		return StaticBootstrapState{}, false, err
	}

	if !inCache {
		return StaticBootstrapState{}, false, nil
	}

	var st StaticBootstrapState
	if err := cache.LoadStruct(ctx, StaticBootstrapStateCacheKey, &st); err != nil {
		return StaticBootstrapState{}, false, err
	}

	st.FirstMaster = strings.TrimSpace(st.FirstMaster)
	if st.TouchedHosts == nil {
		st.TouchedHosts = []string{}
	}

	return st, true, nil
}

// InitStaticBootstrapState records the elected first master and an explicit empty touched-hosts
// set on a fresh run so an early abort knows no host has been modified yet, while preserving
// any prior FirstMaster and TouchedHosts on reruns.
func InitStaticBootstrapState(ctx context.Context, cache Cache, defaultFirstMaster string) (StaticBootstrapState, error) {
	if cache == nil {
		return StaticBootstrapState{FirstMaster: strings.TrimSpace(defaultFirstMaster), TouchedHosts: []string{}}, nil
	}

	st, inCache, err := LoadStaticBootstrapState(ctx, cache)
	if err != nil {
		return StaticBootstrapState{}, fmt.Errorf("load %s from the state cache: %w", StaticBootstrapStateCacheKey, err)
	}

	changed := !inCache
	if st.FirstMaster == "" && strings.TrimSpace(defaultFirstMaster) != "" {
		st.FirstMaster = strings.TrimSpace(defaultFirstMaster)
		changed = true
	}

	if st.TouchedHosts == nil {
		st.TouchedHosts = []string{}
		changed = true
	}

	if changed {
		if err := cache.SaveStruct(ctx, StaticBootstrapStateCacheKey, st); err != nil {
			return StaticBootstrapState{}, fmt.Errorf("save %s to the state cache: %w", StaticBootstrapStateCacheKey, err)
		}
	}

	return st, nil
}

func RecordTouchedStaticHost(ctx context.Context, cache Cache, host string) error {
	host = strings.TrimSpace(host)
	if cache == nil || host == "" {
		return nil
	}

	st, _, err := LoadStaticBootstrapState(ctx, cache)
	if err != nil {
		return err
	}

	if slices.Contains(st.TouchedHosts, host) {
		return nil
	}

	st.TouchedHosts = append(st.TouchedHosts, host)
	sort.Strings(st.TouchedHosts)

	return cache.SaveStruct(ctx, StaticBootstrapStateCacheKey, st)
}

func GetTouchedStaticHosts(ctx context.Context, cache Cache) (map[string]struct{}, bool, error) {
	st, inCache, err := LoadStaticBootstrapState(ctx, cache)
	if err != nil || !inCache {
		return nil, false, err
	}

	hosts := make(map[string]struct{}, len(st.TouchedHosts))
	for _, h := range st.TouchedHosts {
		if trimmed := strings.TrimSpace(h); trimmed != "" {
			hosts[trimmed] = struct{}{}
		}
	}

	return hosts, true, nil
}
