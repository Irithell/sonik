package fingerprint

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

type goldenFixtureFile struct {
	Cases []goldenCase `json:"cases"`
}

type goldenCase struct {
	Name                  string   `json:"name"`
	MinOverlap            int      `json:"min_overlap"`
	Query                 []uint32 `json:"query"`
	Signature             []uint32 `json:"signature"`
	ExpectedScored        bool     `json:"expected_scored"`
	ExpectedSimilarity    float64  `json:"expected_similarity"`
	ExpectedOffsetFrames  int      `json:"expected_offset_frames"`
	ExpectedOverlapFrames int      `json:"expected_overlap_frames"`
}

func TestGoldenMatcher_RegressionFixtures(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "golden_cases.json"))
	if err != nil {
		t.Fatalf("failed to read golden_cases.json: %v", err)
	}
	var fixture goldenFixtureFile
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("invalid golden_cases.json: %v", err)
	}
	if len(fixture.Cases) < 6 {
		t.Fatalf("expected at least 6 golden cases, got %d", len(fixture.Cases))
	}

	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			res, scored := ScorePair(tc.Query, tc.Signature, tc.MinOverlap, 0)
			if scored != tc.ExpectedScored {
				t.Fatalf("scored=%v, want %v (res=%+v)", scored, tc.ExpectedScored, res)
			}
			if !scored {
				return
			}
			if math.Abs(res.Similarity-tc.ExpectedSimilarity) > 1e-4 {
				t.Fatalf("similarity=%v, want %v (±1e-4)", res.Similarity, tc.ExpectedSimilarity)
			}
			if res.OffsetFrames != tc.ExpectedOffsetFrames {
				t.Fatalf("offset_frames=%d, want %d", res.OffsetFrames, tc.ExpectedOffsetFrames)
			}
			if res.OverlapFrames != tc.ExpectedOverlapFrames {
				t.Fatalf("overlap_frames=%d, want %d", res.OverlapFrames, tc.ExpectedOverlapFrames)
			}
			if tc.Name == "unrelated_random" && (res.Similarity < 0.5 || res.Similarity > 0.7) {
				t.Fatalf("expected unrelated similarity in [0.5, 0.7], got %v", res.Similarity)
			}
		})
	}
}

func TestGoldenMatcher_TwoStoresMarginFromLabelOutsideTopK(t *testing.T) {
	query := make([]uint32, 16) // distinct frames: repeated frames are not compared
	for i := range query {
		query[i] = uint32(i) << 16
	}
	sameB := make([]uint32, 16)
	for i := range sameB {
		sameB[i] = query[i] ^ 1 // similarity = 1 - 1/32 = 0.9688
	}
	otherC := make([]uint32, 16)
	for i := range otherC {
		otherC[i] = query[i] ^ 0x0f // similarity = 1 - 4/32 = 0.8750
	}

	entries := []StoreSignature{
		{Store: "store-a", Signature: Signature{ID: "a1", Label: "target", Variant: "original", Fingerprint: query}},
		{Store: "store-a", Signature: Signature{ID: "a2", Label: "target", Variant: "pitch:+2", Fingerprint: sameB}},
		{Store: "store-b", Signature: Signature{ID: "b1", Label: "other", Variant: "original", Fingerprint: otherC}},
	}

	// topK=2 holds both "target" entries from store-a; "other" in store-b is #3 outside topK.
	matches, margin := RankStoreSignatures(query, entries, 8, 0, 2)
	if len(matches) != 2 {
		t.Fatalf("expected 2 matches, got %d", len(matches))
	}
	wantMargin := 0.125 // 1.0 - 0.875
	if margin == nil || math.Abs(*margin-wantMargin) > 1e-4 {
		t.Fatalf("expected distinct_label_margin=%v from store-b label outside top_k, got %v", wantMargin, margin)
	}
}
