package lexstore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
)

// SearchHit is one ranked result.
type SearchHit struct {
	ChunkID           string
	LogicalDocumentID string
	SourceID          string
	// PartitionID is the partition that answered: the queried one, or its
	// base when the hit was served through it.
	PartitionID string
	Name        string
	Content     string
	Metadata    map[string]string
	Score       float64
}

// QueryMode selects the retrieval method.
type QueryMode string

const (
	// ModeKeyword is BM25 over identifier-split terms.
	ModeKeyword QueryMode = "keyword"
	// ModeName is name-trigram matching: partial and misspelled names.
	ModeName QueryMode = "name"
	// ModeHybrid fuses keyword and name results by reciprocal rank.
	ModeHybrid QueryMode = "hybrid"
)

// DefaultMode is used when QueryOptions.Mode is empty.
const DefaultMode = ModeHybrid

// QueryFilter scopes a query to sources and a partition.
type QueryFilter struct {
	SourceID  string
	SourceIDs []string
	// PartitionID queries a derived partition: its own chunks for the files
	// it analysed, its base's for everything else. "" queries the live
	// partition, which never sees derived chunks.
	PartitionID string
}

// ResolvedSourceIDs returns the effective source filter (nil: all sources).
func (f QueryFilter) ResolvedSourceIDs() []string {
	if sid := NormalizeSourceID(f.SourceID); sid != "" {
		return []string{sid}
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range f.SourceIDs {
		if sid := NormalizeSourceID(raw); sid != "" && !seen[sid] {
			seen[sid] = true
			out = append(out, sid)
		}
	}
	return out
}

// QueryOptions configures Query.
type QueryOptions struct {
	Limit  int       // default 10, max 100
	Mode   QueryMode // "" = DefaultMode
	Rerank bool      // apply Options.Reranker
}

// Query retrieves hits for q, one per logical document, best first.
func (s *Store) Query(ctx context.Context, space, q string, filter QueryFilter, opts QueryOptions) ([]SearchHit, error) {
	start := time.Now()
	mode := opts.Mode
	if mode == "" {
		mode = DefaultMode
	}
	label := string(mode)
	if opts.Rerank && s.opts.Reranker != nil {
		label += "+rerank"
	}
	hits, err := s.query(ctx, space, q, filter, mode, opts)
	s.opts.Observer.Query(label, time.Since(start), len(hits), err)
	return hits, err
}

// ctxCheckEvery is how many index entries a read scans between checks of its
// context: often enough that a canceled query stops within milliseconds,
// rarely enough that the check costs nothing.
const ctxCheckEvery = 1024

// commonTermFraction and commonTermFloor bound how many postings one query
// term or trigram may read. A term in more than max(fraction of the corpus,
// floor) chunks is skipped: its IDF makes it worth almost nothing to the
// ranking, and reading its whole posting list is what made sentence-length
// queries take seconds. The floor keeps small corpora exact.
const (
	commonTermFraction = 0.2
	commonTermFloor    = 500
)

func commonTermCap(n int64) int {
	return max(int(float64(n)*commonTermFraction), commonTermFloor)
}

var errScanLimit = errors.New("lexstore: scan limit reached")

// scanQuery is scan for the read path: it returns ctx's error once ctx is
// done, and stops after limit entries (limit > 0), reporting truncated.
func (s *Store) scanQuery(ctx context.Context, prefix string, limit int, fn func(key, val []byte) error) (truncated bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	seen := 0
	err = s.scan(prefix, func(k, v []byte) error {
		seen++
		if seen%ctxCheckEvery == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if limit > 0 && seen > limit {
			return errScanLimit
		}
		return fn(k, v)
	})
	if errors.Is(err, errScanLimit) {
		return true, nil
	}
	return false, err
}

// queryStopwords are English function words: in a sentence-length query they
// match nearly every chunk and say nothing about which. Dropped from QUERIES
// only; the index keeps every term.
var queryStopwords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true, "but": true, "nor": true,
	"is": true, "are": true, "was": true, "were": true, "be": true, "been": true, "being": true, "am": true,
	"it": true, "its": true, "this": true, "that": true, "these": true, "those": true,
	"of": true, "to": true, "in": true, "on": true, "at": true, "by": true, "for": true, "with": true,
	"from": true, "as": true, "into": true, "about": true, "than": true, "then": true,
	"i": true, "me": true, "my": true, "we": true, "us": true, "our": true, "you": true, "your": true,
	"he": true, "she": true, "his": true, "her": true, "they": true, "them": true, "their": true,
	"has": true, "have": true, "had": true, "do": true, "does": true, "did": true, "done": true,
	"not": true, "no": true, "so": true, "if": true, "there": true, "here": true,
	"what": true, "which": true, "who": true, "whom": true, "how": true, "why": true, "when": true, "where": true,
	"can": true, "could": true, "would": true, "should": true, "will": true, "shall": true, "may": true, "might": true, "must": true,
	"just": true, "much": true, "very": true, "some": true, "also": true, "too": true,
	"think": true, "thoughts": true, "please": true, "maybe": true, "really": true, "thing": true, "things": true,
}

// queryTerms is Terms(q) without stopwords, or Terms(q) itself when the
// query is nothing but stopwords.
func queryTerms(q string) map[string]int {
	all := Terms(q)
	out := make(map[string]int, len(all))
	for t, n := range all {
		if !queryStopwords[t] {
			out[t] = n
		}
	}
	if len(out) == 0 {
		return all
	}
	return out
}

func (s *Store) query(ctx context.Context, space, q string, filter QueryFilter, mode QueryMode, opts QueryOptions) ([]SearchHit, error) {
	if err := requireSpace(space); err != nil {
		return nil, err
	}
	if strings.TrimSpace(q) == "" {
		return nil, fmt.Errorf("query is required")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	k := min(limit*8, 500)
	partitionID := normalizePartitionID(filter.PartitionID)
	overlays, err := s.overlayContexts(space, partitionID)
	if err != nil {
		return nil, err
	}
	if len(overlays) > 0 {
		k = min(k*2, 1000)
	}
	sc := newScope(filter.ResolvedSourceIDs(), partitionID, overlays)

	var hits []SearchHit
	switch mode {
	case ModeKeyword:
		kw, err := s.bm25(ctx, space, q, k, sc)
		if err != nil {
			return nil, err
		}
		hits = dedupeByDocument(kw)
	case ModeName:
		nm, err := s.nameMatches(ctx, space, q, k, sc)
		if err != nil {
			return nil, err
		}
		hits = dedupeByDocument(nm)
	case ModeHybrid:
		kw, err := s.bm25(ctx, space, q, k, sc)
		if err != nil {
			return nil, err
		}
		nm, err := s.nameMatches(ctx, space, q, k, sc)
		if err != nil {
			return nil, err
		}
		hits = FuseRRF(dedupeByDocument(kw), dedupeByDocument(nm))
	default:
		return nil, fmt.Errorf("unknown query mode %q", mode)
	}
	if opts.Rerank && s.opts.Reranker != nil {
		return s.opts.Reranker.Rerank(q, hits, limit), nil
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func dedupeByDocument(cand []SearchHit) []SearchHit {
	sort.SliceStable(cand, func(i, j int) bool { return cand[i].Score > cand[j].Score })
	seen := map[string]bool{}
	out := make([]SearchHit, 0, len(cand))
	for _, h := range cand {
		key := h.LogicalDocumentID + "\x00" + h.SourceID
		if !seen[key] {
			seen[key] = true
			out = append(out, h)
		}
	}
	return out
}

// scope decides which postings a query may see from the posting's own
// source and partition, before any chunk is loaded.
type scope struct {
	sources   map[string]bool // nil: every source
	partition string
	overlays  map[string]*overlayCtx
}

func newScope(sources []string, partition string, overlays map[string]*overlayCtx) *scope {
	sc := &scope{partition: partition, overlays: overlays}
	if len(sources) > 0 {
		sc.sources = map[string]bool{}
		for _, s := range sources {
			sc.sources[s] = true
		}
	}
	return sc
}

func (sc *scope) sourceOK(src string) bool { return sc.sources == nil || sc.sources[src] }

func (sc *scope) partitionOK(src, part string) bool {
	if sc.partition == "" {
		return part == ""
	}
	if part == sc.partition {
		return true
	}
	oc := sc.overlays[src]
	return oc != nil && part == oc.baseID
}

func (s *Store) corpusStats(space string, sc *scope) (n int64, avgLen float64, err error) {
	var total int64
	err = s.scan(pStat+space+"\x00", func(k, v []byte) error {
		f := strings.SplitN(string(k), "\x00", 2)
		if len(f) != 2 || !sc.sourceOK(f[0]) || !sc.partitionOK(f[0], f[1]) {
			return nil
		}
		var st statRec
		if decode(v, &st) == nil {
			n += st.Count
			total += st.TotalLen
		}
		return nil
	})
	if n > 0 {
		avgLen = float64(total) / float64(n)
	}
	return n, avgLen, err
}

func (s *Store) bm25(ctx context.Context, space, q string, k int, sc *scope) ([]SearchHit, error) {
	qterms := queryTerms(q)
	if len(qterms) == 0 {
		return nil, nil
	}
	n, avgLen, err := s.corpusStats(space, sc)
	if err != nil || n == 0 || avgLen == 0 {
		return nil, err
	}
	maxDF := commonTermCap(n)
	scores := map[string]float64{}
	type posting struct {
		id      string
		tf, len float64
	}
	for term := range qterms {
		var ps []posting
		truncated, err := s.scanQuery(ctx, pTerm+join(space, term)+"\x00", maxDF, func(kk, v []byte) error {
			tf, length, src, part := decodePosting(v)
			if tf > 0 && sc.sourceOK(src) && sc.partitionOK(src, part) {
				ps = append(ps, posting{string(kk), float64(tf), float64(length)})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if truncated {
			continue // in so many chunks it would rank nothing
		}
		df := float64(len(ps))
		if df == 0 {
			continue
		}
		idf := math.Log(1 + (float64(n)-df+0.5)/(df+0.5))
		for _, p := range ps {
			scores[p.id] += idf * (p.tf * (bm25K1 + 1)) / (p.tf + bm25K1*(1-bm25B+bm25B*p.len/avgLen))
		}
	}
	return s.topHits(scores, k, sc)
}

// nameMinOverlap is the share of a query unit's trigrams a chunk's names must
// contain for that unit to count as matched (see nameUnits).
const nameMinOverlap = 0.5

// nameMaxWords bounds how many words of a query name matching considers, so a
// pasted log or stack trace cannot turn one query into thousands of scans.
const nameMaxWords = 64

// nameMatches ranks chunks by how much of the query their names match.
//
// The query is split into units (nameUnits): each word, and each adjacent
// pair of words joined. A unit counts as matched by a chunk when the chunk's
// names hold at least nameMinOverlap of its trigrams. Each unit is weighted by
// how rare it is among names (log(1 + chunks / chunks matching it), as BM25
// weights a word), and a chunk's score is the weighted share of the query's
// unit trigrams its matched units cover. So "the notes page is hard to
// browse" scores NotesPage on "notes", "page" and "notespage", while a name
// that only shares a common word such as "data" scores far less.
//
// Matching the whole query at once instead (one trigram set, one threshold)
// left long queries with no name matches at all: no name holds half the
// trigrams of a sentence. A one-word query is one unit, so it scores exactly
// as the whole-query match did.
func (s *Store) nameMatches(ctx context.Context, space, q string, k int, sc *scope) ([]SearchHit, error) {
	units := nameUnits(q)
	if len(units) == 0 {
		return nil, nil
	}
	n, _, err := s.corpusStats(space, sc)
	if err != nil {
		return nil, err
	}
	maxPostings := commonTermCap(n)
	// unitsOf: the units each distinct trigram belongs to.
	unitsOf := map[string][]int{}
	for i, u := range units {
		for _, g := range u {
			unitsOf[g] = append(unitsOf[g], i)
		}
	}
	// size: each unit's trigram count, less the trigrams too common to read
	// (in more names than maxPostings). A unit is judged on what was read.
	size := make([]int, len(units))
	for i, u := range units {
		size[i] = len(u)
	}
	// counts: per chunk, how many of each unit's trigrams its names hold.
	counts := map[string][]int{}
	for g, us := range unitsOf {
		var ids []string
		truncated, err := s.scanQuery(ctx, pTri+join(space, g)+"\x00", maxPostings, func(kk, v []byte) error {
			f := strings.SplitN(string(v), "\x00", 2)
			if len(f) != 2 || !sc.sourceOK(f[0]) || !sc.partitionOK(f[0], f[1]) {
				return nil
			}
			ids = append(ids, string(kk))
			return nil
		})
		if err != nil {
			return nil, err
		}
		if truncated {
			for _, u := range us {
				size[u]--
			}
			continue
		}
		for _, id := range ids {
			c := counts[id]
			if c == nil {
				c = make([]int, len(units))
				counts[id] = c
			}
			for _, u := range us {
				c[u]++
			}
		}
	}
	passes := func(unit, cnt int) bool {
		return size[unit] > 0 && float64(cnt) >= float64(size[unit])*nameMinOverlap
	}
	// df: how many chunks match each unit.
	df := make([]int, len(units))
	for _, c := range counts {
		for i, n := range c {
			if passes(i, n) {
				df[i]++
			}
		}
	}
	n = max(n, int64(len(counts)), 1)
	// weight: a unit few names match says more than one many names match.
	// total: the weighted size of the whole query, so a one-unit query scores
	// matched/len(unit) whatever its weight.
	weight := make([]float64, len(units))
	total := 0.0
	for i := range units {
		weight[i] = math.Log(1 + float64(n)/float64(max(df[i], 1)))
		total += float64(size[i]) * weight[i]
	}
	if total == 0 {
		return nil, nil
	}
	scores := map[string]float64{}
	for id, c := range counts {
		matched := 0.0
		for i, cnt := range c {
			if passes(i, cnt) {
				matched += float64(cnt) * weight[i]
			}
		}
		if matched > 0 {
			scores[id] = matched / total
		}
	}
	return s.topHits(scores, k, sc)
}

// nameUnits splits a query into the pieces name matching scores separately,
// each as its distinct trigrams: every word (as Terms reads a word, whole and
// lowercased), and every adjacent pair of words joined, so "notes page" also
// asks for "notespage" and a sentence still finds the CamelCase name it
// mentions. Repeated units count once. Units of a single trigram (three-letter
// words such as "the" or "top") are dropped when any longer unit exists: they
// occur inside too many names to say anything. At most nameMaxWords words are
// read.
func nameUnits(q string) [][]string {
	words := contentWords(queryWords(q, nameMaxWords))
	seen := map[string]bool{}
	var units [][]string
	longest := 0
	add := func(w string) {
		if seen[w] {
			return
		}
		seen[w] = true
		if g := distinctTrigrams(w); len(g) > 0 {
			units = append(units, g)
			longest = max(longest, len(g))
		}
	}
	for i, w := range words {
		add(w)
		if i > 0 {
			add(words[i-1] + w)
		}
	}
	if longest <= 1 {
		return units
	}
	kept := units[:0]
	for _, u := range units {
		if len(u) > 1 {
			kept = append(kept, u)
		}
	}
	return kept
}

// queryWords is the query's words in order, lowercased, read the way Terms
// reads them (runs of letters, digits and '_'), at most limit of them.
func queryWords(q string, limit int) []string {
	var out []string
	var word []rune
	flush := func() {
		if len(word) > 0 && len(out) < limit {
			out = append(out, strings.ToLower(string(word)))
		}
		word = word[:0]
	}
	for _, r := range q {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			word = append(word, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// contentWords is words without stopwords, or words itself when every word
// is one. Adjacent pairs are formed after the drop, so "the notes page"
// still asks for "notespage".
func contentWords(words []string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		if !queryStopwords[w] {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return words
	}
	return out
}

// distinctTrigrams is trigramsOf(term) without repeats, in first-seen order.
func distinctTrigrams(term string) []string {
	var out []string
	seen := map[string]bool{}
	for _, g := range trigramsOf(term) {
		if !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	return out
}

func (s *Store) topHits(scores map[string]float64, k int, sc *scope) ([]SearchHit, error) {
	type scored struct {
		id    string
		score float64
	}
	ranked := make([]scored, 0, len(scores))
	for id, v := range scores {
		ranked = append(ranked, scored{id, v})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score == ranked[j].score {
			return ranked[i].id < ranked[j].id
		}
		return ranked[i].score > ranked[j].score
	})
	if len(ranked) > k {
		ranked = ranked[:k]
	}
	hits := make([]SearchHit, 0, len(ranked))
	for _, r := range ranked {
		raw, ok, err := s.get(pChunk + r.id)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		var rec chunkRec
		if err := decode(raw, &rec); err != nil {
			return nil, fmt.Errorf("chunk %s: %w", r.id, err)
		}
		hits = append(hits, SearchHit{
			ChunkID: rec.ID, LogicalDocumentID: rec.LogicalID, SourceID: rec.Source, PartitionID: rec.Partition,
			Name: rec.Name, Content: rec.Content, Metadata: rec.Metadata, Score: r.score,
		})
	}
	return s.filterByPartition(hits, sc.partition, sc.overlays), nil
}
