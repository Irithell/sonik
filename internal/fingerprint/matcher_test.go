package fingerprint

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestComputeSlidingSimilarity_OffsetAlignment(t *testing.T) {
	ref := []uint32{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}
	query := []uint32{999, 888, 777, 10, 20, 30, 40, 50, 60, 70, 80, 90, 100}

	res, ok := ComputeSlidingSimilarity(query, ref, 8)
	if !ok {
		t.Fatal("expected valid sliding match")
	}
	if res.Similarity != 1.0 {
		t.Fatalf("expected similarity 1.0, got %f", res.Similarity)
	}
	if res.OffsetFrames != 3 {
		t.Fatalf("expected offset 3, got %d", res.OffsetFrames)
	}
}

func TestRankMatches_DistinctLabelMargin(t *testing.T) {
	base := []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	sigs := []Signature{
		{ID: "1", Label: "alpha", Variant: "original", Fingerprint: base},
		{ID: "2", Label: "alpha", Variant: "pitch:+1", Fingerprint: base},
		{ID: "3", Label: "beta", Variant: "original", Fingerprint: []uint32{0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff}},
	}

	matches, margin := RankMatches(base, sigs, 8, 2)
	if len(matches) != 2 {
		t.Fatalf("expected topK 2 matches, got %d", len(matches))
	}
	if margin <= 0.5 {
		t.Fatalf("expected distinct-label margin > 0.5 even with duplicate label variants, got %f", margin)
	}
}

type benchProfile struct {
	name     string
	sigLen   int
	queryLen int
}

var benchProfiles = []benchProfile{
	{name: "realistic", sigLen: 40, queryLen: 240},
	{name: "heavy", sigLen: 250, queryLen: 100},
}

func makeSyntheticFingerprint(rng *rand.Rand, frames int) []uint32 {
	fp := make([]uint32, frames)
	for i := range fp {
		fp[i] = rng.Uint32()
	}
	return fp
}

func BenchmarkScorePair(b *testing.B) {
	rng := rand.New(rand.NewSource(42))
	for _, prof := range benchProfiles {
		query := makeSyntheticFingerprint(rng, prof.queryLen)
		ref := makeSyntheticFingerprint(rng, prof.sigLen)
		b.Run(prof.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _ = ScorePair(query, ref, 8)
			}
		})
	}
}

func BenchmarkRankMatches(b *testing.B) {
	sizes := []int{10, 100, 1000, 10000}
	for _, prof := range benchProfiles {
		for _, size := range sizes {
			rng := rand.New(rand.NewSource(42))
			query := makeSyntheticFingerprint(rng, prof.queryLen)
			sigs := make([]Signature, size)
			for i := 0; i < size; i++ {
				sigs[i] = Signature{
					ID:          fmt.Sprintf("sig-%05d", i),
					Label:       fmt.Sprintf("label-%03d", i%50),
					Variant:     "original",
					Fingerprint: makeSyntheticFingerprint(rng, prof.sigLen),
				}
			}
			b.Run(fmt.Sprintf("%s/sigs=%d", prof.name, size), func(b *testing.B) {
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					_, _ = RankMatches(query, sigs, 8, 5)
				}
			})
		}
	}
}
