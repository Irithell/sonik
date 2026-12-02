// Package fingerprint computes bit-level Hamming similarity over Chromaprint sub-fingerprints.
package fingerprint

import (
	"math"
	"math/bits"
	"sort"
)

// Signature stores a registered Chromaprint reference and its metadata.
type Signature struct {
	ID              string            `json:"id"`
	Label           string            `json:"label"`
	Variant         string            `json:"variant"`
	CreatedAt       string            `json:"created_at"`
	DurationSeconds float64           `json:"duration_seconds"`
	Fingerprint     []uint32          `json:"fingerprint"`
	Metadata        map[string]string `json:"metadata,omitempty"`
}

// Match records the alignment score between a query and a [Signature].
type Match struct {
	SignatureID   string  `json:"signature_id"`
	Label         string  `json:"label"`
	Variant       string  `json:"variant"`
	Similarity    float64 `json:"similarity"`
	OffsetFrames  int     `json:"offset_frames"`
	OverlapFrames int     `json:"overlap_frames"`
}

// SlidingResult holds the highest-scoring offset alignment for a signature pair.
type SlidingResult struct {
	Similarity    float64
	OffsetFrames  int
	OverlapFrames int
}

// StoreSignature associates a [Signature] with its source store name without mutating [Signature].
type StoreSignature struct {
	Store     string
	Signature Signature
}

// StoreMatch records a [Match] together with the source store name.
type StoreMatch struct {
	Match
	Store string `json:"store"`
}

// ScorePair returns the maximum bit-level Hamming similarity between query and ref
// across all offsets with at least minOverlapFrames overlapping frames.
func ScorePair(query []uint32, ref []uint32, minOverlapFrames int) (SlidingResult, bool) {
	return ComputeSlidingSimilarity(query, ref, minOverlapFrames)
}

// InformativeFrames counts frames that differ from the previous frame.
// Chromaprint emits the same sub-fingerprint for every frame of silence or a steady
// signal, so repeated frames carry no information and are not compared.
func InformativeFrames(fp []uint32) int {
	n := 0
	for i := range fp {
		if i == 0 || fp[i] != fp[i-1] {
			n++
		}
	}
	return n
}

// ComputeSlidingSimilarity computes the maximum bit-level Hamming similarity
// between query and ref across all offsets with at least minOverlapFrames overlapping
// informative query frames (see [InformativeFrames]); repeated query frames are skipped.
func ComputeSlidingSimilarity(query []uint32, ref []uint32, minOverlapFrames int) (SlidingResult, bool) {
	qLen := len(query)
	rLen := len(ref)

	if qLen < minOverlapFrames || rLen < minOverlapFrames {
		return SlidingResult{}, false
	}

	// informative[i] is the number of informative query frames in query[:i].
	informative := make([]int, qLen+1)
	for i := range query {
		informative[i+1] = informative[i]
		if i == 0 || query[i] != query[i-1] {
			informative[i+1]++
		}
	}
	if informative[qLen] < minOverlapFrames {
		return SlidingResult{}, false
	}

	bestSim := -1.0
	bestOffset := 0
	bestOverlap := 0

	minOffset := -(rLen - minOverlapFrames)
	maxOffset := qLen - minOverlapFrames

	for offset := minOffset; offset <= maxOffset; offset++ {
		startQ := 0
		startR := 0
		if offset > 0 {
			startQ = offset
		} else if offset < 0 {
			startR = -offset
		}

		overlap := qLen - startQ
		if rLen-startR < overlap {
			overlap = rLen - startR
		}
		compared := informative[startQ+overlap] - informative[startQ]
		if compared < minOverlapFrames {
			continue
		}

		bitErrors := 0
		for i := 0; i < overlap; i++ {
			q := startQ + i
			if q > 0 && query[q] == query[q-1] {
				continue
			}
			bitErrors += bits.OnesCount32(query[q] ^ ref[startR+i])
		}

		similarity := 1.0 - float64(bitErrors)/float64(compared*32)
		if similarity > bestSim {
			bestSim = similarity
			bestOffset = offset
			bestOverlap = compared
		}
	}

	if bestSim < 0 {
		return SlidingResult{}, false
	}

	return SlidingResult{
		Similarity:    math.Round(bestSim*10000) / 10000,
		OffsetFrames:  bestOffset,
		OverlapFrames: bestOverlap,
	}, true
}

// RankMatches returns up to topK [Match] entries sorted by descending similarity
// and the similarity margin between the top match and the highest-scoring match of a distinct label,
// or nil when no signature of a different label scored.
func RankMatches(query []uint32, signatures []Signature, minOverlapFrames int, topK int) ([]Match, *float64) {
	wrapped := make([]StoreSignature, len(signatures))
	for i, s := range signatures {
		wrapped[i] = StoreSignature{Signature: s}
	}
	storeMatches, distinctMargin := RankStoreSignatures(query, wrapped, minOverlapFrames, topK)
	out := make([]Match, len(storeMatches))
	for i, m := range storeMatches {
		out[i] = m.Match
	}
	return out, distinctMargin
}

// ScoreAllStoreSignatures computes sliding similarity for all entries before ranking or top-K truncation.
func ScoreAllStoreSignatures(query []uint32, entries []StoreSignature, minOverlapFrames int) []StoreMatch {
	all := make([]StoreMatch, 0, len(entries))
	for _, entry := range entries {
		res, ok := ScorePair(query, entry.Signature.Fingerprint, minOverlapFrames)
		if !ok {
			continue
		}
		all = append(all, StoreMatch{
			Store: entry.Store,
			Match: Match{
				SignatureID:   entry.Signature.ID,
				Label:         entry.Signature.Label,
				Variant:       entry.Signature.Variant,
				Similarity:    res.Similarity,
				OffsetFrames:  res.OffsetFrames,
				OverlapFrames: res.OverlapFrames,
			},
		})
	}
	return all
}

// RankStoreSignatures scores every entry across all stores, computes distinct_label_margin over the
// full merged score list before truncation, and returns up to topK matches. The margin is nil when no
// signature of a different label scored.
func RankStoreSignatures(query []uint32, entries []StoreSignature, minOverlapFrames int, topK int) ([]StoreMatch, *float64) {
	if topK < 1 {
		topK = 1
	}

	all := ScoreAllStoreSignatures(query, entries, minOverlapFrames)

	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Similarity != all[j].Similarity {
			return all[i].Similarity > all[j].Similarity
		}
		if all[i].Store != all[j].Store {
			return all[i].Store < all[j].Store
		}
		return all[i].SignatureID < all[j].SignatureID
	})

	// nil when no signature of a different label scored: there is nothing to be separated from.
	var distinctMargin *float64
	if len(all) > 0 {
		for _, m := range all[1:] {
			if m.Label != all[0].Label {
				margin := math.Round((all[0].Similarity-m.Similarity)*10000) / 10000
				distinctMargin = &margin
				break
			}
		}
	}

	if len(all) > topK {
		all = all[:topK]
	}

	return all, distinctMargin
}
