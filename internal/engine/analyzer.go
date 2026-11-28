// Package engine coordinates audio extraction, signature storage, and similarity ranking.
package engine

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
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

// AudioSource identifies a file path or in-memory audio buffer for registration.
type AudioSource struct {
	FilePath   string
	Data       []byte
	SourceName string
}

// SourceNameFromPath returns the base filename without directory or extension.
func SourceNameFromPath(filePath string) string {
	base := filepath.Base(filePath)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// WarnPossibleDuplicate is emitted when a newly registered reference closely matches an existing signature.
const WarnPossibleDuplicate = "WARN_POSSIBLE_DUPLICATE"

// Warning represents a non-fatal advisory attached to a successful operation response.
type Warning struct {
	Code        string  `json:"code"`
	SignatureID string  `json:"signature_id,omitempty"`
	Label       string  `json:"label,omitempty"`
	Variant     string  `json:"variant,omitempty"`
	Similarity  float64 `json:"similarity,omitempty"`
}

// RegisterOptions configures pitch variants, ID pattern, and metadata for [Analyzer.Register].
type RegisterOptions struct {
	PitchShiftsSemitones []float64
	IDPattern            string
	Metadata             map[string]string
}

// Analyzer coordinates audio extraction, signature persistence, and fingerprint ranking.
type Analyzer struct {
	cfg        config.Config
	extractor  audio.FeatureExtractor
	store      *store.Store
	logger     *slog.Logger
	now        func() time.Time
	randReader io.Reader
}

// New validates cfg, loads the signature store, and returns an initialized [Analyzer].
func New(cfg config.Config, logger *slog.Logger) (*Analyzer, error) {
	return NewWithExtractor(cfg, audio.NewExtractor(cfg), logger)
}

// NewWithExtractor creates an [Analyzer] using the provided [audio.FeatureExtractor].
func NewWithExtractor(cfg config.Config, extractor audio.FeatureExtractor, logger *slog.Logger) (*Analyzer, error) {
	if err := cfg.Validate(); err != nil {
		return nil, serrors.Wrap(serrors.CodeInvalidConfig, "invalid configuration", err)
	}
	if extractor == nil {
		return nil, serrors.New(serrors.CodeInvalidConfig, "extractor must not be nil")
	}

	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	s, err := store.NewWithOptionsAndFormat(cfg.StorePath, store.Format(cfg.StoreFormat), cfg.LockTimeout)
	if err != nil {
		return nil, err
	}
	if err := s.Load(); err != nil {
		_ = s.Close()
		return nil, err
	}

	return &Analyzer{
		cfg:        cfg,
		extractor:  extractor,
		store:      s,
		logger:     logger,
		now:        time.Now,
		randReader: rand.Reader,
	}, nil
}

// SetClock overrides the clock function used for ID generation and created_at timestamps.
func (a *Analyzer) SetClock(fn func() time.Time) {
	if fn != nil {
		a.now = fn
	}
}

// SetRandReader overrides the random byte reader used by {rand} and {uuid} ID placeholders.
func (a *Analyzer) SetRandReader(r io.Reader) {
	if r != nil {
		a.randReader = r
	}
}

// RegisterFile extracts fingerprints from filePath and stores each variant under label.
func (a *Analyzer) RegisterFile(
	ctx context.Context,
	filePath string,
	label string,
	opts RegisterOptions,
) ([]fingerprint.Signature, error) {
	created, _, err := a.RegisterFileWithWarnings(ctx, filePath, label, opts)
	return created, err
}

// RegisterFileWithWarnings extracts fingerprints from filePath, stores each variant, and returns any warnings.
func (a *Analyzer) RegisterFileWithWarnings(
	ctx context.Context,
	filePath string,
	label string,
	opts RegisterOptions,
) ([]fingerprint.Signature, []Warning, error) {
	return a.RegisterWithWarnings(ctx, AudioSource{
		FilePath:   filePath,
		SourceName: SourceNameFromPath(filePath),
	}, label, opts)
}

// Register extracts fingerprints from src and stores each variant under label.
func (a *Analyzer) Register(
	ctx context.Context,
	src AudioSource,
	label string,
	opts RegisterOptions,
) ([]fingerprint.Signature, error) {
	created, _, err := a.RegisterWithWarnings(ctx, src, label, opts)
	return created, err
}

// RegisterWithWarnings extracts fingerprints from src, stores each variant, and returns any duplicate warnings.
func (a *Analyzer) RegisterWithWarnings(
	ctx context.Context,
	src AudioSource,
	label string,
	opts RegisterOptions,
) ([]fingerprint.Signature, []Warning, error) {
	pattern := opts.IDPattern
	if pattern == "" {
		pattern = a.cfg.IDPattern
	}
	tmpl, err := compileIDPattern(pattern)
	if err != nil {
		return nil, nil, err
	}

	if label == "" {
		return nil, nil, serrors.New(serrors.CodeInvalidInput, "label must not be empty")
	}

	regTime := a.now().UTC()
	createdAt := regTime.Format(time.RFC3339)

	var base audio.Features
	if src.Data != nil {
		if len(src.Data) == 0 {
			return nil, nil, serrors.New(serrors.CodeInvalidInput, "input audio is empty")
		}
		if a.cfg.MaxInputBytes > 0 && int64(len(src.Data)) > a.cfg.MaxInputBytes {
			return nil, nil, serrors.New(
				serrors.CodeInvalidInput,
				fmt.Sprintf("input audio exceeds max_input_bytes (%d > %d)", len(src.Data), a.cfg.MaxInputBytes),
			)
		}
		base, err = a.extractor.ExtractFromBytes(ctx, src.Data)
	} else {
		base, err = a.extractor.ExtractFromFile(ctx, src.FilePath)
	}
	if err != nil {
		return nil, nil, err
	}

	if len(base.Fingerprint) < a.cfg.MinOverlapFrames {
		return nil, nil, serrors.New(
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
		} else if src.Data != nil {
			fp, err = a.extractor.ExtractPitchShiftedFromBytes(ctx, src.Data, st)
			if err != nil {
				return nil, nil, err
			}
		} else {
			fp, err = a.extractor.ExtractPitchShiftedFromFile(ctx, src.FilePath, st)
			if err != nil {
				return nil, nil, err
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

		created = append(created, fingerprint.Signature{
			Label:           label,
			Variant:         variant,
			CreatedAt:       createdAt,
			DurationSeconds: base.Metadata.AnalyzedDurationSeconds,
			Fingerprint:     fp,
			Metadata:        opts.Metadata,
		})
	}

	warnings, err := a.detectDuplicateWarnings(created)
	if err != nil {
		return nil, nil, err
	}

	if err := a.assignIDsAndPersist(tmpl, src.SourceName, regTime, created); err != nil {
		return nil, nil, err
	}

	a.logger.Info("signature registered", "label", label, "source", src.SourceName, "variants_created", len(created))
	return created, warnings, nil
}

func (a *Analyzer) detectDuplicateWarnings(pending []fingerprint.Signature) ([]Warning, error) {
	if a.cfg.DupThreshold <= 0 || len(pending) == 0 {
		return nil, nil
	}

	probe := pending[0]
	for _, s := range pending {
		if s.Variant == "original" {
			probe = s
			break
		}
	}

	existing, err := a.store.List()
	if err != nil {
		return nil, err
	}
	if len(existing) == 0 {
		return nil, nil
	}

	matches, _ := fingerprint.RankMatches(probe.Fingerprint, existing, a.cfg.MinOverlapFrames, 1)
	if len(matches) == 0 || matches[0].Similarity < a.cfg.DupThreshold {
		return nil, nil
	}

	top := matches[0]
	return []Warning{{
		Code:        WarnPossibleDuplicate,
		SignatureID: top.SignatureID,
		Label:       top.Label,
		Variant:     top.Variant,
		Similarity:  top.Similarity,
	}}, nil
}

func (a *Analyzer) assignIDsAndPersist(
	tmpl idTemplate,
	sourceName string,
	regTime time.Time,
	sigs []fingerprint.Signature,
) error {
	if len(sigs) == 0 {
		return nil
	}

	maxAttempts := 1
	if tmpl.hasRandom {
		maxAttempts = 11 // 1 initial attempt + up to 10 retries on random collision
	}

	for attempt := 0; attempt < maxAttempts; attempt++ {
		seenIDs := make(map[string]struct{}, len(sigs))
		inCallDupID := ""

		for i := range sigs {
			id, err := tmpl.expand(idExpandInput{
				Label:       sigs[i].Label,
				Variant:     sigs[i].Variant,
				Filename:    sourceName,
				Fingerprint: sigs[i].Fingerprint,
				Now:         regTime,
				RandReader:  a.randReader,
			})
			if err != nil {
				return err
			}
			if _, dup := seenIDs[id]; dup && inCallDupID == "" {
				inCallDupID = id
			}
			seenIDs[id] = struct{}{}
			sigs[i].ID = id
		}

		if inCallDupID != "" {
			if !tmpl.hasRandom {
				return serrors.New(
					serrors.CodeIDConflict,
					fmt.Sprintf("duplicate signature ID %q across variants; add {variant} to --id-pattern", inCallDupID),
				)
			}
			continue
		}

		err := a.store.AddBatch(sigs)
		if err == nil {
			return nil
		}
		if serrors.ExtractCode(err) == serrors.CodeIDConflict && tmpl.hasRandom && attempt+1 < maxAttempts {
			continue
		}
		return err
	}

	return serrors.New(serrors.CodeIDConflict, "signature ID conflict persisted after 10 random retries")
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

// Close releases underlying store resources (such as SQLite connections).
func (a *Analyzer) Close() error {
	return a.store.Close()
}

// RemoveSignature deletes the signature with the given id.
func (a *Analyzer) RemoveSignature(id string) error {
	return a.store.Remove(id)
}

// RemoveByLabel deletes all signatures matching label and returns their removed IDs.
func (a *Analyzer) RemoveByLabel(label string) ([]string, error) {
	return a.store.RemoveByLabel(label)
}

// Export writes all signatures from the store into outPath atomically using outFormat.
func (a *Analyzer) Export(outPath string, outFormat store.Format, overwrite bool) (int, error) {
	if strings.TrimSpace(outPath) == "" {
		return 0, serrors.New(serrors.CodeInvalidInput, "export requires --out path")
	}
	if _, err := store.ParseFormat(string(outFormat)); err != nil {
		return 0, err
	}

	absSrc, errSrc := filepath.Abs(a.cfg.StorePath)
	absDst, errDst := filepath.Abs(outPath)
	if errSrc == nil && errDst == nil && filepath.Clean(absSrc) == filepath.Clean(absDst) {
		return 0, serrors.New(serrors.CodeInvalidInput, "--out must not be the same path as --store")
	}

	if !overwrite {
		if _, err := os.Stat(outPath); err == nil {
			return 0, serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("export target %s already exists (pass --overwrite to replace)", outPath))
		} else if !os.IsNotExist(err) {
			return 0, serrors.Wrap(serrors.CodeStoreIO, "failed to stat export target", err)
		}
	}

	sigs, err := a.store.List()
	if err != nil {
		return 0, err
	}

	resolvedFmt, err := store.ResolveFormat(outFormat, outPath)
	if err != nil {
		return 0, err
	}

	outDir := filepath.Dir(outPath)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 0, serrors.Wrap(serrors.CodeStoreIO, "failed to create export directory", err)
	}
	tmpFile, err := os.CreateTemp(outDir, ".sonik-export-*.tmp")
	if err != nil {
		return 0, serrors.Wrap(serrors.CodeStoreIO, "failed to create temporary export file", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	// Remove empty temp file before backend writes so SQLite won't treat an empty placeholder specially.
	_ = os.Remove(tmpPath)

	cleanupTemp := func() {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + ".lock")
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}

	dstStore, err := store.NewWithOptionsAndFormat(tmpPath, resolvedFmt, a.cfg.LockTimeout)
	if err != nil {
		cleanupTemp()
		return 0, err
	}
	if err := dstStore.Load(); err != nil {
		_ = dstStore.Close()
		cleanupTemp()
		return 0, err
	}
	if len(sigs) > 0 {
		if err := dstStore.AddBatch(sigs); err != nil {
			_ = dstStore.Close()
			cleanupTemp()
			return 0, err
		}
	} else if resolvedFmt != store.FormatSQLite {
		// Ensure non-SQLite empty stores still produce a valid empty file on disk.
		if err := dstStore.AddBatch([]fingerprint.Signature{}); err != nil {
			_ = dstStore.Close()
			cleanupTemp()
			return 0, err
		}
	}
	if err := dstStore.Close(); err != nil {
		cleanupTemp()
		return 0, err
	}

	if _, statErr := os.Stat(tmpPath); os.IsNotExist(statErr) {
		// Empty json/jsonl file when 0 signatures.
		var empty []byte
		if resolvedFmt == store.FormatJSON {
			empty = []byte("{\n  \"version\": 2,\n  \"signatures\": []\n}")
		}
		if err := os.WriteFile(tmpPath, empty, 0o644); err != nil {
			cleanupTemp()
			return 0, serrors.Wrap(serrors.CodeStoreIO, "failed to write empty export file", err)
		}
	}

	if err := store.RenameAtomic(tmpPath, outPath); err != nil {
		cleanupTemp()
		return 0, serrors.Wrap(serrors.CodeStoreIO, "failed to move export file into place", err)
	}
	_ = os.Remove(tmpPath + ".lock")
	_ = os.Remove(tmpPath + "-wal")
	_ = os.Remove(tmpPath + "-shm")
	if resolvedFmt == store.FormatSQLite {
		_ = os.Remove(outPath + "-wal")
		_ = os.Remove(outPath + "-shm")
	}

	return len(sigs), nil
}

// Import reads signatures from inPath using inFormat and inserts them into the analyzer store.
func (a *Analyzer) Import(inPath string, inFormat store.Format, onConflict string) (imported int, skipped int, err error) {
	if strings.TrimSpace(inPath) == "" {
		return 0, 0, serrors.New(serrors.CodeInvalidInput, "import requires --in path")
	}
	if _, err := store.ParseFormat(string(inFormat)); err != nil {
		return 0, 0, err
	}
	switch onConflict {
	case "", "fail":
		onConflict = "fail"
	case "skip":
	default:
		return 0, 0, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("invalid --on-conflict value %q (must be fail or skip)", onConflict))
	}

	info, err := os.Stat(inPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, 0, serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("import file %s does not exist", inPath))
		}
		return 0, 0, serrors.Wrap(serrors.CodeInvalidInput, "failed to stat import file", err)
	}
	if info.IsDir() {
		return 0, 0, serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("import path %s is a directory", inPath))
	}

	srcStore, err := store.NewWithOptionsAndFormat(inPath, inFormat, a.cfg.LockTimeout)
	if err != nil {
		return 0, 0, err
	}
	defer srcStore.Close()
	if err := srcStore.Load(); err != nil {
		return 0, 0, err
	}
	sigs, err := srcStore.List()
	if err != nil {
		return 0, 0, err
	}
	if len(sigs) == 0 {
		return 0, 0, nil
	}

	if onConflict == "skip" {
		return a.store.AddSkipExisting(sigs)
	}
	if err := a.store.AddBatch(sigs); err != nil {
		return 0, 0, err
	}
	return len(sigs), 0, nil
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
