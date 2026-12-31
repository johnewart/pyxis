package lexstore

import "fmt"

// PrefixUsage is the approximate on-disk size of one key prefix.
type PrefixUsage struct {
	Prefix string
	Label  string
	// ApproxBytes is pebble's EstimateDiskUsage over the prefix's key range:
	// sstables that only partly overlap the range are counted whole, and
	// data still in the memtable is not counted at all.
	ApproxBytes uint64
}

// Usage is a point-in-time report of the store's disk and memory use.
type Usage struct {
	Path            string
	DiskBytes       uint64 // every file pebble owns (sstables, WAL, manifest)
	MemTableBytes   uint64
	BlockCacheBytes int64
	Prefixes        []PrefixUsage
}

// usagePrefixes lists every key prefix the store writes, with a readable name.
var usagePrefixes = []struct{ prefix, label string }{
	{pChunk, "chunks"},
	{pFile, "file index"},
	{pTerm, "term postings"},
	{pTri, "name trigrams"},
	{pStat, "partition statistics"},
	{pMeta, "source identities"},
	{pOverlay, "overlay records"},
	{pOwned, "overlay owned paths"},
	{pStamp, "indexed content stamps"},
}

// prefixUpper returns the smallest key greater than every key with prefix p.
func prefixUpper(p string) []byte {
	b := []byte(p)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return b[:i+1]
		}
	}
	return nil
}

// Usage reports disk and memory use, with an estimate per key prefix. It
// reads pebble's file metadata only, never the keys, so its cost does not
// grow with the number of keys.
func (s *Store) Usage() (Usage, error) {
	m := s.kv.Metrics()
	out := Usage{
		Path:            s.path,
		DiskBytes:       m.DiskSpaceUsage(),
		MemTableBytes:   m.MemTable.Size,
		BlockCacheBytes: m.BlockCache.Size,
	}
	for _, p := range usagePrefixes {
		n, err := s.kv.EstimateDiskUsage([]byte(p.prefix), prefixUpper(p.prefix))
		if err != nil {
			return Usage{}, fmt.Errorf("lexstore: estimate disk usage of %q: %w", p.prefix, err)
		}
		out.Prefixes = append(out.Prefixes, PrefixUsage{Prefix: p.prefix, Label: p.label, ApproxBytes: n})
	}
	return out, nil
}
