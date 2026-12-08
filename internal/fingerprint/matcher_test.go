package fingerprint

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestComputeSlidingSimilarity_OffsetAlignment(t *testing.T) {
	ref := []uint32{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}
	query := []uint32{999, 888, 777, 10, 20, 30, 40, 50, 60, 70, 80, 90, 100}

	res, ok := ComputeSlidingSimilarity(query, ref, 8, 0)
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

// silentFrame is the sub-fingerprint fpcalc emits for every frame of digital silence.
const silentFrame = 627964279

func repeatFrame(v uint32, n int) []uint32 {
	fp := make([]uint32, n)
	for i := range fp {
		fp[i] = v
	}
	return fp
}

func TestComputeSlidingSimilarity_SilenceDoesNotMatch(t *testing.T) {
	silence := repeatFrame(silentFrame, 50)
	audio := []uint32{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}
	refWithSilentIntro := append(repeatFrame(silentFrame, 20), audio...)

	if res, ok := ComputeSlidingSimilarity(silence, silence, 8, 0); ok {
		t.Fatalf("silent query matched silent reference: %+v", res)
	}
	if res, ok := ComputeSlidingSimilarity(silence, refWithSilentIntro, 8, 0); ok {
		t.Fatalf("silent query matched silent intro of reference: %+v", res)
	}

	// Real audio preceded by silence still matches, compared only on its informative frames.
	query := append(repeatFrame(silentFrame, 30), audio...)
	res, ok := ComputeSlidingSimilarity(query, refWithSilentIntro, 8, 0)
	if !ok || res.Similarity != 1.0 || res.OverlapFrames != len(audio) {
		t.Fatalf("expected exact match on %d informative frames, got ok=%v %+v", len(audio), ok, res)
	}
}

func TestInformativeFrames(t *testing.T) {
	cases := []struct {
		fp   []uint32
		want int
	}{
		{nil, 0},
		{repeatFrame(silentFrame, 40), 1},
		{[]uint32{1, 1, 2, 2, 3, 1}, 4},
	}
	for _, c := range cases {
		if got := InformativeFrames(c.fp); got != c.want {
			t.Fatalf("InformativeFrames(%v) = %d, want %d", c.fp, got, c.want)
		}
	}
}

func TestRankMatches_DistinctLabelMargin(t *testing.T) {
	base := []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	sigs := []Signature{
		{ID: "1", Label: "alpha", Variant: "original", Fingerprint: base},
		{ID: "2", Label: "alpha", Variant: "pitch:+1", Fingerprint: base},
		{ID: "3", Label: "beta", Variant: "original", Fingerprint: []uint32{0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff}},
	}

	matches, margin := RankMatches(base, sigs, 8, 0, 2)
	if len(matches) != 2 {
		t.Fatalf("expected topK 2 matches, got %d", len(matches))
	}
	if margin == nil || *margin <= 0.5 {
		t.Fatalf("expected distinct-label margin > 0.5 even with duplicate label variants, got %v", margin)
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
				_, _ = ScorePair(query, ref, 8, 0)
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
					_, _ = RankMatches(query, sigs, 8, 0, 5)
				}
			})
		}
	}
}

func TestRankMatches_DistinctLabelMarginNilWithoutCompetingLabel(t *testing.T) {
	base := []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	flipped := make([]uint32, len(base))
	for i, v := range base {
		flipped[i] = v ^ 0xff
	}

	cases := []struct {
		name  string
		query []uint32
		sigs  []Signature
	}{
		{
			name:  "single label with several variants",
			query: base,
			sigs: []Signature{
				{ID: "1", Label: "alpha", Variant: "original", Fingerprint: base},
				{ID: "2", Label: "alpha", Variant: "pitch:+2", Fingerprint: flipped},
			},
		},
		{
			name:  "empty store",
			query: base,
			sigs:  nil,
		},
		{
			name:  "no signature with enough overlap",
			query: base[:4],
			sigs: []Signature{
				{ID: "1", Label: "alpha", Variant: "original", Fingerprint: base},
				{ID: "2", Label: "beta", Variant: "original", Fingerprint: flipped},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, margin := RankMatches(tc.query, tc.sigs, 8, 0, 5)
			if margin != nil {
				t.Fatalf("expected nil distinct-label margin, got %v", *margin)
			}
		})
	}
}

func distinctFrames(rng *rand.Rand, n int) []uint32 {
	fp := make([]uint32, n)
	for i := range fp {
		fp[i] = rng.Uint32()
	}
	return fp
}

func TestComputeSlidingSimilarity_Coverage(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	ref := distinctFrames(rng, 20)

	long := append(append(distinctFrames(rng, 15), ref...), distinctFrames(rng, 15)...)
	excerpt := append([]uint32(nil), ref[5:15]...)

	cases := []struct {
		name  string
		query []uint32
		ref   []uint32
	}{
		{name: "short reference inside long query", query: long, ref: ref},
		{name: "short query inside long reference", query: excerpt, ref: ref},
		{name: "same length", query: ref, ref: ref},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, ok := ComputeSlidingSimilarity(tc.query, tc.ref, 8, 0.7)
			if !ok || res.Similarity != 1 || res.Coverage != 1 {
				t.Fatalf("expected similarity 1 and coverage 1, got ok=%v %+v", ok, res)
			}
		})
	}
}

func TestComputeSlidingSimilarity_MinCoverageSkipsEdgeAlignment(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	ref := distinctFrames(rng, 20)
	// The query ends with the first 8 reference frames: the only exact alignment covers
	// 8 of the 20 frames of the shorter fingerprint (coverage 0.4).
	query := append(distinctFrames(rng, 22), ref[:8]...)

	res, ok := ComputeSlidingSimilarity(query, ref, 8, 0)
	if !ok || res.Similarity != 1 || res.OverlapFrames != 8 || res.Coverage != 0.4 {
		t.Fatalf("min coverage 0: expected the edge alignment (similarity 1, overlap 8, coverage 0.4), got ok=%v %+v", ok, res)
	}

	res, ok = ComputeSlidingSimilarity(query, ref, 8, 0.5)
	if !ok {
		t.Fatal("min coverage 0.5: expected another alignment to be scored")
	}
	if res.Similarity >= 0.9 || res.Coverage < 0.5 || res.OverlapFrames < 10 {
		t.Fatalf("min coverage 0.5: expected the edge alignment to be skipped, got %+v", res)
	}

	if _, ok := ComputeSlidingSimilarity(ref[:9], ref, 8, 1.1); ok {
		t.Fatal("coverage above 1 can never be met: expected no alignment")
	}
}

func TestBitBias(t *testing.T) {
	alternating := []uint32{0xaaaaaaaa, 0x55555555, 0xaaaaaaaa, 0x55555555}
	if got := BitBias(alternating); got != 0 {
		t.Fatalf("every bit on in half the frames: expected 0, got %v", got)
	}

	// Small values: the high 28 bits are always off, as with a steady sound.
	steady := []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	if got := BitBias(steady); got < 0.4 {
		t.Fatalf("mostly fixed bits: expected a bias of at least 0.4, got %v", got)
	}

	// Repeated frames are ignored, like in matching.
	if a, b := BitBias([]uint32{0xaaaaaaaa, 0x55555555}), BitBias([]uint32{0xaaaaaaaa, 0xaaaaaaaa, 0xaaaaaaaa, 0x55555555}); a != b {
		t.Fatalf("repeated frames changed the bias: %v vs %v", a, b)
	}

	if got := BitBias(nil); got != 0 {
		t.Fatalf("empty fingerprint: expected 0, got %v", got)
	}
}

func TestRankStoreSignatures_ReferenceCoverage(t *testing.T) {
	// Frames with balanced bits, each different from the previous one.
	frames := func(seed uint32, n int) []uint32 {
		out := make([]uint32, n)
		for i, x := 0, seed; i < n; i++ {
			x = x*1664525 + 1013904223
			out[i] = x ^ (x >> 13) ^ 0x9e3779b9
		}
		return out
	}
	short := frames(1, 20)
	long := append(append([]uint32{}, short...), frames(2, 30)...)
	entries := []StoreSignature{
		{Signature: Signature{ID: "a-long", Label: "long", Fingerprint: long}},
		{Signature: Signature{ID: "b-short", Label: "short", Fingerprint: short}},
	}

	// The query is the short reference: both score 1.0 and coverage 1, but it covers only 40% of "long".
	matches, _ := RankStoreSignatures(short, entries, 8, 0, 5)
	got := map[string]float64{}
	for _, m := range matches {
		if m.Similarity != 1 || m.Coverage != 1 {
			t.Fatalf("expected similarity and coverage 1, got %+v", m)
		}
		got[m.Label] = m.ReferenceCoverage
	}
	if got["short"] != 1 || got["long"] != 0.4 {
		t.Fatalf("expected reference_coverage short=1 long=0.4, got %v", got)
	}
}
