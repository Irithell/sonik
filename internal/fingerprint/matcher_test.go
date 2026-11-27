package fingerprint

import "testing"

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
