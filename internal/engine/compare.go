package engine

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
	"github.com/Irithell/sonik/internal/store"
)

// CompareSide identifies one signature in a directional store comparison pair.
type CompareSide struct {
	Store       string `json:"store"`
	SignatureID string `json:"signature_id"`
	Label       string `json:"label"`
	Variant     string `json:"variant"`
}

// ComparePair holds the best B match found for an A signature above the comparison threshold.
type ComparePair struct {
	A             CompareSide `json:"a"`
	B             CompareSide `json:"b"`
	Similarity    float64     `json:"similarity"`
	OffsetFrames  int         `json:"offset_frames"`
	OverlapFrames int         `json:"overlap_frames"`
	Coverage      float64     `json:"coverage"`
}

// CompareCounts summarizes the number of signatures inspected in each input store.
type CompareCounts struct {
	ASignatures int `json:"a_signatures"`
	BSignatures int `json:"b_signatures"`
}

// CompareResult is the JSON payload returned by `sonik compare`.
type CompareResult struct {
	Threshold float64       `json:"threshold"`
	Compared  CompareCounts `json:"compared"`
	Pairs     []ComparePair `json:"pairs"`
}

// CompareOptions configures a read-only directional comparison from store A to store B.
type CompareOptions struct {
	PathA            string
	PathB            string
	Threshold        float64
	MinOverlapFrames int
	MinCoverage      float64
	Concurrency      int
}

// CompareStores directionally matches each signature in PathA against its best match in PathB.
func CompareStores(opts CompareOptions) (CompareResult, error) {
	if strings.TrimSpace(opts.PathA) == "" || strings.TrimSpace(opts.PathB) == "" {
		return CompareResult{}, serrors.New(serrors.CodeInvalidInput, "compare requires both --a and --b store paths")
	}
	if opts.Threshold < 0 || opts.Threshold > 1 {
		return CompareResult{}, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("compare threshold %v must be between 0 and 1", opts.Threshold))
	}
	if opts.MinOverlapFrames < 1 {
		return CompareResult{}, serrors.New(serrors.CodeInvalidConfig, "min_overlap must be >= 1")
	}
	if opts.MinCoverage < 0 || opts.MinCoverage > 1 {
		return CompareResult{}, serrors.New(serrors.CodeInvalidConfig, "min_coverage must be between 0 and 1")
	}

	sigsA, err := store.ReadOnlySignatures(opts.PathA, store.FormatAuto)
	if err != nil {
		return CompareResult{}, err
	}
	sigsB, err := store.ReadOnlySignatures(opts.PathB, store.FormatAuto)
	if err != nil {
		return CompareResult{}, err
	}

	sameStore := canonicalPath(opts.PathA) == canonicalPath(opts.PathB)
	result := CompareResult{
		Threshold: opts.Threshold,
		Compared: CompareCounts{
			ASignatures: len(sigsA),
			BSignatures: len(sigsB),
		},
		Pairs: []ComparePair{},
	}

	if len(sigsA) == 0 || len(sigsB) == 0 {
		return result, nil
	}

	workers := opts.Concurrency
	if workers < 1 {
		workers = 1
	}
	if workers > len(sigsA) {
		workers = len(sigsA)
	}

	matchesByA := make([]ComparePair, len(sigsA))
	matched := make([]bool, len(sigsA))

	jobs := make(chan int, len(sigsA))
	for i := range sigsA {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idxA := range jobs {
				sigA := sigsA[idxA]
				bestSim := -1.0
				bestBIdx := -1
				var bestRes fingerprint.SlidingResult

				for idxB, sigB := range sigsB {
					if sameStore && sigA.ID == sigB.ID {
						continue
					}
					res, ok := fingerprint.ScorePair(sigA.Fingerprint, sigB.Fingerprint, opts.MinOverlapFrames, opts.MinCoverage)
					if !ok {
						continue
					}
					if res.Similarity > bestSim || (res.Similarity == bestSim && bestBIdx >= 0 && sigB.ID < sigsB[bestBIdx].ID) {
						bestSim = res.Similarity
						bestBIdx = idxB
						bestRes = res
					}
				}

				if bestBIdx >= 0 && bestRes.Similarity >= opts.Threshold {
					sigB := sigsB[bestBIdx]
					matched[idxA] = true
					matchesByA[idxA] = ComparePair{
						A: CompareSide{
							Store:       opts.PathA,
							SignatureID: sigA.ID,
							Label:       sigA.Label,
							Variant:     sigA.Variant,
						},
						B: CompareSide{
							Store:       opts.PathB,
							SignatureID: sigB.ID,
							Label:       sigB.Label,
							Variant:     sigB.Variant,
						},
						Similarity:    bestRes.Similarity,
						OffsetFrames:  bestRes.OffsetFrames,
						OverlapFrames: bestRes.OverlapFrames,
						Coverage:      bestRes.Coverage,
					}
				}
			}
		}()
	}
	wg.Wait()

	for i, ok := range matched {
		if ok {
			result.Pairs = append(result.Pairs, matchesByA[i])
		}
	}

	sort.SliceStable(result.Pairs, func(i, j int) bool {
		if result.Pairs[i].Similarity != result.Pairs[j].Similarity {
			return result.Pairs[i].Similarity > result.Pairs[j].Similarity
		}
		if result.Pairs[i].A.Store != result.Pairs[j].A.Store {
			return result.Pairs[i].A.Store < result.Pairs[j].A.Store
		}
		if result.Pairs[i].A.SignatureID != result.Pairs[j].A.SignatureID {
			return result.Pairs[i].A.SignatureID < result.Pairs[j].A.SignatureID
		}
		return result.Pairs[i].B.SignatureID < result.Pairs[j].B.SignatureID
	})

	return result, nil
}

func canonicalPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	return filepath.Clean(abs)
}
