/*
Copyright 2026 Flant JSC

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

package dexauthenticator

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"k8s.io/apimachinery/pkg/types"
)

// The physical limits still apply to the two Secret keys. Bound the work and
// memory of both readers even for highly repetitive input. The proxy also
// refuses a clients.json larger than 4 MiB after decompression.
const (
	expansionFactor = 4
	maxDecodedBytes = 4 << 20
)

func isGzip(data []byte) bool {
	return bytes.HasPrefix(data, []byte{0x1f, 0x8b})
}

func decodeMember(data []byte, limit int) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("decompressed table exceeds %d bytes", maxDecodedBytes)
	}
	return raw, nil
}

// Each key is a single JSON document after decompression. Independent gzip
// members let us charge a namespace for its own bytes, including the owners,
// without depending on the compression ratio of another tenant.
type compressedTable struct {
	data         map[string][]byte
	shares       map[string]int
	size         int
	decodedBytes int // actual bytes across both decompressed keys
	firstSize    int // actual size of the first namespace without the two separators
}

type tableEncoder struct {
	writer          *gzip.Writer
	decodedBytes    int
	clients, owners bytes.Buffer
}

func (e *tableEncoder) write(dst *bytes.Buffer, raw []byte) error {
	e.decodedBytes += len(raw)
	e.writer.Reset(dst)
	if _, err := e.writer.Write(raw); err != nil {
		return err
	}
	return e.writer.Close()
}

// namespace appends the two gzip members and returns their combined size.
func (e *tableEncoder) namespace(records []Record, owners map[string]types.UID, first bool) (int, error) {
	ids := make(map[string]types.UID, len(records))
	for _, record := range records {
		key := record.key().String()
		if owners[key] == "" {
			return 0, fmt.Errorf("missing owner for %s", key)
		}
		ids[key] = owners[key]
	}
	clients, err := json.Marshal(records)
	if err != nil {
		return 0, err
	}
	keys, err := json.Marshal(ids)
	if err != nil {
		return 0, err
	}
	// Replace the opening bracket with a separator after the first group.
	member := func(dst *bytes.Buffer, raw []byte) error {
		raw = raw[:len(raw)-1]
		if first {
			raw = raw[1:]
		} else {
			raw[0] = ','
		}
		return e.write(dst, raw)
	}
	before := e.clients.Len() + e.owners.Len()
	if err := member(&e.clients, clients); err != nil {
		return 0, err
	}
	if err := member(&e.owners, keys); err != nil {
		return 0, err
	}
	return e.clients.Len() + e.owners.Len() - before, nil
}

func compressTable(t table) (compressedTable, error) {
	result := compressedTable{data: map[string][]byte{}, shares: map[string]int{}}
	writer, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	if err != nil {
		return result, err
	}
	e := tableEncoder{writer: writer}
	if err := e.write(&e.clients, fmt.Appendf(nil, `{"generation":%d,"clients":[`, t.file.Generation)); err != nil {
		return result, err
	}
	if err := e.write(&e.owners, []byte("{")); err != nil {
		return result, err
	}
	// buildTablesOnce sorts records by namespace, then name.
	for start := 0; start < len(t.file.Clients); {
		ns := t.file.Clients[start].Namespace
		end := start + 1
		for end < len(t.file.Clients) && t.file.Clients[end].Namespace == ns {
			end++
		}
		// Charge every namespace as if it followed another. On the wire only
		// the first group lacks separators. Measure both forms for that group.
		c, o, decoded := e.clients.Len(), e.owners.Len(), e.decodedBytes
		result.shares[ns], err = e.namespace(t.file.Clients[start:end], t.owners, false)
		if err == nil && start == 0 {
			e.decodedBytes = decoded
			e.clients.Truncate(c)
			e.owners.Truncate(o)
			result.firstSize, err = e.namespace(t.file.Clients[start:end], t.owners, true)
		}
		if err != nil {
			return result, err
		}
		start = end
	}
	if err := e.write(&e.clients, []byte("]}")); err != nil {
		return result, err
	}
	if err := e.write(&e.owners, []byte("}")); err != nil {
		return result, err
	}
	result.data[TableKey] = e.clients.Bytes()
	result.data[OwnersKey] = e.owners.Bytes()
	result.size = e.clients.Len() + e.owners.Len()
	result.decodedBytes = e.decodedBytes
	return result, nil
}

// Find a fitting prefix in admission order, then try smaller changes
// after the first refusal. The normal retry pass restores previous
// records, resolves hosts and verifies the final encoded size.
func fitCompressed(t table, changes []types.NamespacedName, ns string, limit int) ([]fullRecord, error) {
	if len(changes) == 0 {
		return nil, nil
	}
	priority := make(map[types.NamespacedName]int, len(changes))
	for i, k := range changes {
		priority[k] = i
	}
	prefix := func(mid int) table {
		trial := t
		trial.file.Clients = slices.DeleteFunc(slices.Clone(t.file.Clients), func(r Record) bool {
			i, ok := priority[r.key()]
			return ok && i >= mid
		})
		return trial
	}
	low, high := 0, len(changes)
	for high-low > 1 {
		mid := (low + high) / 2
		packed, err := compressTable(prefix(mid))
		if err != nil {
			return nil, err
		}
		size := packed.size
		if ns != "" {
			size = packed.shares[ns]
		}
		if size > limit {
			high = mid
		} else {
			low = mid
		}
	}
	// The next record did not fit. Smaller records after it still may.
	full := make([]fullRecord, 1, len(changes)-low)
	full[0] = fullRecord{key: changes[low], overShare: ns != ""}
	if high == len(changes) {
		return full, nil
	}
	refused, err := fitRemaining(t, prefix(low), changes[high:], ns, limit)
	return append(full, refused...), err
}

// fitRemaining measures each candidate against the records admitted so far.
func fitRemaining(t, admitted table, changes []types.NamespacedName, ns string, limit int) ([]fullRecord, error) {
	var full []fullRecord
	packed, err := compressTable(admitted)
	if err != nil {
		return nil, err
	}
	groups := map[string][]Record{}
	first := ""
	for _, r := range admitted.file.Clients {
		if first == "" {
			first = r.Namespace
		}
		groups[r.Namespace] = append(groups[r.Namespace], r)
	}
	// Only the changed namespace needs recompression. For the global
	// budget use actual bytes, including any change to the first group.
	writer, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	e := tableEncoder{writer: writer}
	for _, key := range changes {
		name := key.Namespace
		records := groups[name]
		r, found := t.record(key)
		if !found {
			return nil, fmt.Errorf("missing candidate %s", key)
		}
		pos, _ := slices.BinarySearchFunc(records, r, compareRecords)
		records = slices.Insert(records, pos, r)
		e.clients.Reset()
		e.owners.Reset()
		isFirst := ns == "" && (first == "" || name <= first)
		size, err := e.namespace(records, t.owners, isFirst)
		if err != nil {
			return nil, err
		}
		total := packed.size - packed.shares[name] + size
		if isFirst && first != "" {
			// Replace the previous first group or charge its separators
			// when another namespace takes its place.
			total += packed.shares[first] - packed.firstSize
		}
		if (ns == "" && total > limit) || (ns != "" && size > limit) {
			groups[name] = slices.Delete(records, pos, pos+1)
			full = append(full, fullRecord{key: key, overShare: ns != ""})
			continue
		}
		groups[name] = records
		if isFirst {
			// A later insertion may move this group away from the front.
			first, packed.firstSize = name, size
			size, err = e.namespace(records, t.owners, false)
			if err != nil {
				return nil, err
			}
		}
		packed.size, packed.shares[name] = total, size
	}
	return full, nil
}

// Check the namespace limits first. Otherwise a single large namespace
// could cause us to reject new clients from unrelated namespaces.
func (b *builtTable) encodeCompressed(changes []types.NamespacedName, limit, share int) ([]fullRecord, error) {
	packed, err := compressTable(b.table)
	if err != nil {
		return nil, err
	}
	b.packed, b.size = packed, packed.size
	var full []fullRecord
	for ns, size := range packed.shares {
		if size <= share {
			continue
		}
		var local []types.NamespacedName
		for _, key := range changes {
			if key.Namespace == ns {
				local = append(local, key)
			}
		}
		refused, err := fitCompressed(b.table, local, ns, share)
		if err != nil {
			return nil, err
		}
		full = append(full, refused...)
	}
	if len(full) == 0 && packed.size > limit {
		full, err = fitCompressed(b.table, changes, "", limit)
	}
	if err != nil || len(full) > 0 {
		return full, err
	}
	// Retained records can bypass normal admission. Never publish a table
	// that exceeds the storage budget or cannot be read back.
	decodedLimit := min(limit*expansionFactor, maxDecodedBytes)
	if packed.size > limit || packed.decodedBytes > decodedLimit {
		return nil, fmt.Errorf("client table exceeds limits: stored %d/%d, decoded %d/%d", packed.size, limit, packed.decodedBytes, decodedLimit)
	}
	return nil, nil
}
