// Package engine coordinates audio extraction, signature storage, and similarity ranking.
package engine

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"time"

	"github.com/Irithell/sonik/internal/audio"
	"github.com/Irithell/sonik/internal/config"
	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
	"github.com/Irithell/sonik/internal/store"
)

// Signals combines [audio.AcousticSignals] with fingerprint similarity metrics.
type Signals struct {
	audio.AcousticSignals
	MaxSimilarity       float64 `json:"max_similarity"`
	DistinctLabelMargin float64 `json:"distinct_label_margin"`
}

// Timings records per-stage execution times in milliseconds.
type Timings struct {
	DecodeAndAcoustics float64 `json:"decode_and_acoustics"`
	Fingerprint        float64 `json:"fingerprint"`
	Match              float64 `json:"match"`
	Total              float64 `json:"total"`
}

// AnalysisResult holds ranked fingerprint matches, [Signals], [audio.Metadata], and [Timings].
type AnalysisResult struct {
	FingerprintFrames        int                 `json:"fingerprint_frames"`
	HasSufficientFingerprint bool                `json:"has_sufficient_fingerprint"`
	TopMatch                 *fingerprint.Match  `json:"top_match"`
	Matches                  []fingerprint.Match `json:"matches"`
	Signals                  Signals             `json:"signals"`
	Metadata                 audio.Metadata      `json:"metadata"`
	TimingsMs                Timings             `json:"timings_ms"`
}

// RegisterOptions configures pitch variants and metadata for [Analyzer.RegisterFile].
type RegisterOptions struct {
	PitchShiftsSemitones []float64
	Metadata             map[string]string
}

// Analyzer coordinates audio extraction, signature persistence, and fingerprint ranking.
type Analyzer struct {
	cfg       config.Config
	extractor *audio.Extractor
	store     *store.Store
	logger    *slog.Logger
}

// New validates cfg, loads the signature store, and returns an initialized [Analyzer].
func New(cfg config.Config, logger *slog.Logger) (*Analyzer, error) {
	if err := cfg.Validate(); err != nil {
		return nil, serrors.Wrap(serrors.CodeInvalidConfig, "invalid configuration", err)
	}

	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	s := store.New(cfg.StorePath)
	if err := s.Load(); err != nil {
		return nil, err
	}

	return &Analyzer{
		cfg:       cfg,
		extractor: audio.NewExtractor(cfg),
		store:     s,
		logger:    logger,
	}, nil
}

// RegisterFile extracts fingerprints from filePath and stores each variant under label.
func (a *Analyzer) RegisterFile(
	ctx context.Context,
	filePath string,
	label string,
	opts RegisterOptions,
) ([]fingerprint.Signature, error) {
	if label == "" {
		return nil, serrors.New(serrors.CodeInvalidInput, "label must not be empty")
	}

	base, err := a.extractor.ExtractFromFile(ctx, filePath)
	if err != nil {
		return nil, err
	}

	if len(base.Fingerprint) < a.cfg.MinOverlapFrames {
		return nil, serrors.New(
			serrors.CodeFingerprintTooShort,
			fmt.Sprintf("fingerprint has %d frames, minimum required is %d", len(base.Fingerprint), a.cfg.MinOverlapFrames),
		)
	}

	shifts := opts.PitchShiftsSemitones
	if len(shifts) == 0 {
		shifts = []float64{0}
	}

	seen := make(map[float64]struct{}, len(shifts))
	created := make([]fingerprint.Signature, 0, len(shifts))

	for _, st := range shifts {
		if _, exists := seen[st]; exists {
			continue
		}
		seen[st] = struct{}{}

		var fp []uint32
		if st == 0 {
			fp = base.Fingerprint
		} else {
			fp, err = a.extractor.ExtractPitchShiftedFromFile(ctx, filePath, st)
			if err != nil {
				return nil, err
			}
		}

		if len(fp) < a.cfg.MinOverlapFrames {
			continue
		}

		variant := "original"
		if st > 0 {
			variant = fmt.Sprintf("pitch:+%g", st)
		} else if st < 0 {
			variant = fmt.Sprintf("pitch:%g", st)
		}

		sig, err := a.store.Add(fingerprint.Signature{
			Label:           label,
			Variant:         variant,
			DurationSeconds: base.Metadata.AnalyzedDurationSeconds,
			Fingerprint:     fp,
			Metadata:        opts.Metadata,
		})
		if err != nil {
			return nil, err
		}
		created = append(created, sig)
	}

	a.logger.Info("signature registered", "label", label, "variants_created", len(created))
	return created, nil
}

// AnalyzeFile extracts features from filePath and ranks up to topK matching signatures.
func (a *Analyzer) AnalyzeFile(ctx context.Context, filePath string, topK int) (AnalysisResult, error) {
	totalStart := time.Now()
	features, err := a.extractor.ExtractFromFile(ctx, filePath)
	if err != nil {
		return AnalysisResult{}, err
	}
	return a.scoreFeatures(features, topK, totalStart)
}

// AnalyzeBytes extracts features from data and ranks up to topK matching signatures.
func (a *Analyzer) AnalyzeBytes(ctx context.Context, data []byte, topK int) (AnalysisResult, error) {
	totalStart := time.Now()
	features, err := a.extractor.ExtractFromBytes(ctx, data)
	if err != nil {
		return AnalysisResult{}, err
	}
	return a.scoreFeatures(features, topK, totalStart)
}

// ListSignatures returns all signatures from the store.
func (a *Analyzer) ListSignatures() ([]fingerprint.Signature, error) {
	return a.store.List()
}

// RemoveSignature deletes the signature with the given id.
func (a *Analyzer) RemoveSignature(id string) error {
	return a.store.Remove(id)
}

func (a *Analyzer) scoreFeatures(features audio.Features, topK int, totalStart time.Time) (AnalysisResult, error) {
	if topK < 1 {
		topK = a.cfg.TopK
	}

	signatures, err := a.store.List()
	if err != nil {
		return AnalysisResult{}, err
	}

	fpFrames := len(features.Fingerprint)
	sufficient := fpFrames >= a.cfg.MinOverlapFrames

	matchStart := time.Now()
	matches := []fingerprint.Match{}
	distinctMargin := 0.0
	if sufficient {
		matches, distinctMargin = fingerprint.RankMatches(
			features.Fingerprint,
			signatures,
			a.cfg.MinOverlapFrames,
			topK,
		)
	}
	matchMs := math.Round((float64(time.Since(matchStart).Microseconds())/1000.0)*100) / 100
	totalMs := math.Round((float64(time.Since(totalStart).Microseconds())/1000.0)*100) / 100

	var topMatch *fingerprint.Match
	maxSim := 0.0
	if len(matches) > 0 {
		m := matches[0]
		topMatch = &m
		maxSim = m.Similarity
	}

	a.logger.Info(
		"audio analyzed",
		"max_similarity", maxSim,
		"distinct_margin", distinctMargin,
		"total_ms", totalMs,
	)

	return AnalysisResult{
		FingerprintFrames:        fpFrames,
		HasSufficientFingerprint: sufficient,
		TopMatch:                 topMatch,
		Matches:                  matches,
		Signals: Signals{
			AcousticSignals:     features.Acoustics,
			MaxSimilarity:       maxSim,
			DistinctLabelMargin: distinctMargin,
		},
		Metadata: features.Metadata,
		TimingsMs: Timings{
			DecodeAndAcoustics: features.TimingsMs.DecodeAndAcoustics,
			Fingerprint:        features.TimingsMs.Fingerprint,
			Match:              matchMs,
			Total:              totalMs,
		},
	}, nil
}
