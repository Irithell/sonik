package engine

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/Irithell/sonik/internal/audiofiles"
	"github.com/Irithell/sonik/internal/config"
	serrors "github.com/Irithell/sonik/internal/errors"
)

// CalibrateOptions configures threshold optimization over positives and negatives audio directories.
type CalibrateOptions struct {
	Config       config.Config
	Logger       *slog.Logger
	PositivesDir string
	NegativesDir string
	Recursive    bool
	Analyzer     *Analyzer
	AnalyzeFn    func(ctx context.Context, filePath string) (AnalysisResult, error)
}

// CalibrateSetStats holds distribution percentiles for one calibration audio set.
type CalibrateSetStats struct {
	Count                   int     `json:"count"`
	InsufficientFingerprint int     `json:"insufficient_fingerprint"`
	Min                     float64 `json:"min,omitempty"`
	P05                     float64 `json:"p05,omitempty"`
	P50                     float64 `json:"p50,omitempty"`
	P95                     float64 `json:"p95,omitempty"`
	Max                     float64 `json:"max,omitempty"`
}

// CalibrateConfusion summarizes classification outcomes at SuggestedThreshold.
type CalibrateConfusion struct {
	TruePositives  int `json:"true_positives"`
	FalseNegatives int `json:"false_negatives"`
	TrueNegatives  int `json:"true_negatives"`
	FalsePositives int `json:"false_positives"`
}

// CalibrateErrorDetail records the typed error for a failed file during calibration.
type CalibrateErrorDetail struct {
	Code    serrors.Code `json:"code"`
	Message string       `json:"message"`
}

// CalibrateError pairs a failed file path with its error details.
type CalibrateError struct {
	File  string               `json:"file"`
	Error CalibrateErrorDetail `json:"error"`
}

// CalibrateResult is the JSON payload returned by `sonik calibrate`.
type CalibrateResult struct {
	Positives          CalibrateSetStats   `json:"positives"`
	Negatives          CalibrateSetStats   `json:"negatives"`
	SuggestedThreshold *float64            `json:"suggested_threshold"`
	AtSuggested        *CalibrateConfusion `json:"at_suggested,omitempty"`
	Errors             []CalibrateError    `json:"errors,omitempty"`
}

// Calibrate analyzes positives and negatives directories in read-only mode and computes the optimal threshold.
func Calibrate(ctx context.Context, opts CalibrateOptions) (CalibrateResult, error) {
	if strings.TrimSpace(opts.PositivesDir) == "" || strings.TrimSpace(opts.NegativesDir) == "" {
		return CalibrateResult{}, serrors.New(serrors.CodeInvalidConfig, "calibrate requires both --positives and --negatives directories")
	}
	if canonicalPath(opts.PositivesDir) == canonicalPath(opts.NegativesDir) {
		return CalibrateResult{}, serrors.New(serrors.CodeInvalidConfig, "--positives and --negatives must not point to the same directory")
	}

	posFiles, err := audiofiles.ExpandDir(opts.PositivesDir, opts.Recursive)
	if err != nil {
		return CalibrateResult{}, err
	}
	if len(posFiles) == 0 {
		return CalibrateResult{}, serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("no recognized audio files found in positives directory %s", opts.PositivesDir))
	}

	negFiles, err := audiofiles.ExpandDir(opts.NegativesDir, opts.Recursive)
	if err != nil {
		return CalibrateResult{}, err
	}
	if len(negFiles) == 0 {
		return CalibrateResult{}, serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("no recognized audio files found in negatives directory %s", opts.NegativesDir))
	}

	analyzeFn := opts.AnalyzeFn
	if analyzeFn == nil {
		an := opts.Analyzer
		if an == nil {
			an, err = NewReadOnly(opts.Config, opts.Logger)
			if err != nil {
				return CalibrateResult{}, err
			}
			defer an.Close()
		}
		analyzeFn = func(callCtx context.Context, filePath string) (AnalysisResult, error) {
			return an.AnalyzeFile(callCtx, filePath, 1)
		}
	}

	type calibItem struct {
		path string
		isP  bool
		res  AnalysisResult
		err  error
	}

	allItems := make([]calibItem, 0, len(posFiles)+len(negFiles))
	for _, p := range posFiles {
		allItems = append(allItems, calibItem{path: p, isP: true})
	}
	for _, p := range negFiles {
		allItems = append(allItems, calibItem{path: p, isP: false})
	}

	workers := opts.Config.MaxConcurrency
	if workers < 1 {
		workers = 1
	}
	if workers > len(allItems) {
		workers = len(allItems)
	}

	jobs := make(chan int, len(allItems))
	for i := range allItems {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				res, runErr := analyzeFn(ctx, allItems[idx].path)
				allItems[idx].res = res
				allItems[idx].err = runErr
			}
		}()
	}
	wg.Wait()

	var posSims, negSims []float64
	var posInsuff, negInsuff int
	var errs []CalibrateError

	for _, it := range allItems {
		if it.err != nil {
			errs = append(errs, CalibrateError{
				File: it.path,
				Error: CalibrateErrorDetail{
					Code:    serrors.ExtractCode(it.err),
					Message: it.err.Error(),
				},
			})
			continue
		}

		sim := 0.0
		if it.res.HasSufficientFingerprint && it.res.TopMatch != nil {
			sim = it.res.TopMatch.Similarity
		}
		if it.isP {
			if !it.res.HasSufficientFingerprint {
				posInsuff++
			}
			posSims = append(posSims, sim)
		} else {
			if !it.res.HasSufficientFingerprint {
				negInsuff++
			}
			negSims = append(negSims, sim)
		}
	}

	sort.Slice(errs, func(i, j int) bool {
		return errs[i].File < errs[j].File
	})

	suggested, confusion := OptimizeThreshold(posSims, negSims)
	return CalibrateResult{
		Positives:          ComputeCalibrateStats(posSims, posInsuff),
		Negatives:          ComputeCalibrateStats(negSims, negInsuff),
		SuggestedThreshold: suggested,
		AtSuggested:        confusion,
		Errors:             errs,
	}, nil
}

// ComputeCalibrateStats computes min, p05, p50, p95, and max via nearest-rank percentiles.
func ComputeCalibrateStats(sims []float64, insufficientCount int) CalibrateSetStats {
	n := len(sims)
	if n == 0 {
		return CalibrateSetStats{
			Count:                   0,
			InsufficientFingerprint: insufficientCount,
		}
	}
	sorted := make([]float64, n)
	copy(sorted, sims)
	sort.Float64s(sorted)

	return CalibrateSetStats{
		Count:                   n,
		InsufficientFingerprint: insufficientCount,
		Min:                     round4(sorted[0]),
		P05:                     round4(nearestRankPercentile(sorted, 0.05)),
		P50:                     round4(nearestRankPercentile(sorted, 0.50)),
		P95:                     round4(nearestRankPercentile(sorted, 0.95)),
		Max:                     round4(sorted[n-1]),
	}
}

// nearestRankPercentile implements ceil(q * n) with minimum rank 1 (1-based).
func nearestRankPercentile(sorted []float64, q float64) float64 {
	n := len(sorted)
	rank := int(math.Ceil(q * float64(n)))
	if rank < 1 {
		rank = 1
	}
	if rank > n {
		rank = n
	}
	return sorted[rank-1]
}

// OptimizeThreshold sweeps candidate thresholds [0.00, 1.00] in steps of 0.01 and
// maximizes balanced accuracy, breaking ties in favor of the highest threshold.
func OptimizeThreshold(posSims, negSims []float64) (*float64, *CalibrateConfusion) {
	if len(posSims) == 0 || len(negSims) == 0 {
		return nil, nil
	}

	bestAcc := -1.0
	bestThresh := 0.0
	var bestConf CalibrateConfusion

	for step := 0; step <= 100; step++ {
		cand := float64(step) / 100.0
		tp := 0
		for _, s := range posSims {
			if s >= cand {
				tp++
			}
		}
		fn := len(posSims) - tp

		tn := 0
		for _, s := range negSims {
			if s < cand {
				tn++
			}
		}
		fp := len(negSims) - tn

		recallPos := float64(tp) / float64(len(posSims))
		recallNeg := float64(tn) / float64(len(negSims))
		balAcc := (recallPos + recallNeg) / 2.0

		if balAcc > bestAcc+1e-12 || (math.Abs(balAcc-bestAcc) <= 1e-12 && cand >= bestThresh) {
			bestAcc = balAcc
			bestThresh = cand
			bestConf = CalibrateConfusion{
				TruePositives:  tp,
				FalseNegatives: fn,
				TrueNegatives:  tn,
				FalsePositives: fp,
			}
		}
	}

	out := round4(bestThresh)
	return &out, &bestConf
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
