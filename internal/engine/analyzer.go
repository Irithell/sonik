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
	MaxSimilarity       float64  `json:"max_similarity"`
	DistinctLabelMargin *float64 `json:"distinct_label_margin"`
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
	FingerprintFrames        int                      `json:"fingerprint_frames"`
	HasSufficientFingerprint bool                     `json:"has_sufficient_fingerprint"`
	TopMatch                 *fingerprint.StoreMatch  `json:"top_match"`
	Matches                  []fingerprint.StoreMatch `json:"matches"`
	Signals                  Signals                  `json:"signals"`
	Metadata                 audio.Metadata           `json:"metadata"`
	TimingsMs                Timings                  `json:"timings_ms"`
}

// ListEntry pairs a stored [fingerprint.Signature] with its source store name without mutating [fingerprint.Signature].
type ListEntry struct {
	Store string `json:"store"`
	fingerprint.Signature
}

type namedStore struct {
	spec         config.StoreSpec
	store        *store.Store
	readOnlySigs []fingerprint.Signature
	isReadOnly   bool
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

// WarnLowInformationReference is emitted when a newly registered reference is a steady sound
// (noise, a constant tone) whose fingerprint bits barely change, so unrelated steady sounds can
// score above the noise floor against it.
const WarnLowInformationReference = "WARN_LOW_INFORMATION_REFERENCE"

// lowInformationBitBias is the [fingerprint.BitBias] at which register warns. Measured on the
// maintainer corpus: real recordings have a median of 0.18 and p90 of 0.25; steady synthetic
// noise and noise plus tone give 0.27 to 0.43.
const lowInformationBitBias = 0.30

// Warning represents a non-fatal advisory attached to a successful operation response.
type Warning struct {
	Code        string  `json:"code"`
	SignatureID string  `json:"signature_id,omitempty"`
	Label       string  `json:"label,omitempty"`
	Variant     string  `json:"variant,omitempty"`
	Similarity  float64 `json:"similarity,omitempty"`
	BitBias     float64 `json:"bit_bias,omitempty"`
}

// RegisterOptions configures pitch variants, ID pattern, and metadata for [Analyzer.Register].
type RegisterOptions struct {
	PitchShiftsSemitones []float64
	IDPattern            string
	Metadata             map[string]string
}

// Analyzer coordinates audio extraction, signature persistence, and fingerprint ranking.
type Analyzer struct {
	cfg         config.Config
	extractor   audio.FeatureExtractor
	stores      []namedStore
	storeByName map[string]int
	logger      *slog.Logger
	now         func() time.Time
	randReader  io.Reader
}

// New validates cfg, loads every configured signature store, and returns an initialized [Analyzer].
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

	stores := make([]namedStore, 0, len(cfg.Stores))
	byName := make(map[string]int, len(cfg.Stores))
	closeAll := func() {
		for _, ns := range stores {
			_ = ns.store.Close()
		}
	}

	for _, spec := range cfg.Stores {
		s, err := store.NewWithOptionsAndFormat(spec.Path, store.Format(cfg.StoreFormat), cfg.LockTimeout)
		if err != nil {
			closeAll()
			return nil, err
		}
		if err := s.Load(); err != nil {
			_ = s.Close()
			closeAll()
			return nil, err
		}
		byName[spec.Name] = len(stores)
		stores = append(stores, namedStore{spec: spec, store: s})
	}

	return &Analyzer{
		cfg:         cfg,
		extractor:   extractor,
		stores:      stores,
		storeByName: byName,
		logger:      logger,
		now:         time.Now,
		randReader:  rand.Reader,
	}, nil
}

// NewReadOnly loads all configured stores using read-only inspection (no files, .lock, or -wal/-shm created).
func NewReadOnly(cfg config.Config, logger *slog.Logger) (*Analyzer, error) {
	return NewReadOnlyWithExtractor(cfg, audio.NewExtractor(cfg), logger)
}

// NewReadOnlyWithExtractor creates a read-only [Analyzer] with an injectable [audio.FeatureExtractor].
func NewReadOnlyWithExtractor(cfg config.Config, extractor audio.FeatureExtractor, logger *slog.Logger) (*Analyzer, error) {
	if err := cfg.Validate(); err != nil {
		return nil, serrors.Wrap(serrors.CodeInvalidConfig, "invalid configuration", err)
	}
	if extractor == nil {
		return nil, serrors.New(serrors.CodeInvalidConfig, "extractor must not be nil")
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	stores := make([]namedStore, 0, len(cfg.Stores))
	byName := make(map[string]int, len(cfg.Stores))
	for _, spec := range cfg.Stores {
		sigs, err := store.ReadOnlySignatures(spec.Path, store.Format(cfg.StoreFormat))
		if err != nil {
			return nil, err
		}
		byName[spec.Name] = len(stores)
		stores = append(stores, namedStore{
			spec:         spec,
			readOnlySigs: sigs,
			isReadOnly:   true,
		})
	}

	return &Analyzer{
		cfg:         cfg,
		extractor:   extractor,
		stores:      stores,
		storeByName: byName,
		logger:      logger,
		now:         time.Now,
		randReader:  rand.Reader,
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

// RegisterFileForStore extracts fingerprints from filePath into the named worker target store.
func (a *Analyzer) RegisterFileForStore(
	ctx context.Context,
	storeName string,
	filePath string,
	label string,
	opts RegisterOptions,
) ([]fingerprint.Signature, []Warning, error) {
	target, err := a.resolveWriteStoreWorker(storeName)
	if err != nil {
		return nil, nil, err
	}
	return a.registerInto(ctx, target, AudioSource{
		FilePath:   filePath,
		SourceName: SourceNameFromPath(filePath),
	}, label, opts)
}

// RegisterForStore extracts fingerprints from src into the named worker target store.
func (a *Analyzer) RegisterForStore(
	ctx context.Context,
	storeName string,
	src AudioSource,
	label string,
	opts RegisterOptions,
) ([]fingerprint.Signature, []Warning, error) {
	target, err := a.resolveWriteStoreWorker(storeName)
	if err != nil {
		return nil, nil, err
	}
	return a.registerInto(ctx, target, src, label, opts)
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
	target, err := a.requireSingleStore()
	if err != nil {
		return nil, nil, err
	}
	return a.registerInto(ctx, target, src, label, opts)
}

func (a *Analyzer) registerInto(
	ctx context.Context,
	target namedStore,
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

	if n := fingerprint.InformativeFrames(base.Fingerprint); n < a.cfg.MinOverlapFrames {
		return nil, nil, serrors.New(
			serrors.CodeFingerprintTooShort,
			fmt.Sprintf("fingerprint has %d informative frames, minimum required is %d", n, a.cfg.MinOverlapFrames),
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

		if fingerprint.InformativeFrames(fp) < a.cfg.MinOverlapFrames {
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

	warnings, err := a.detectDuplicateWarnings(target, created)
	if err != nil {
		return nil, nil, err
	}
	if bias := fingerprint.BitBias(base.Fingerprint); bias >= lowInformationBitBias {
		warnings = append(warnings, Warning{Code: WarnLowInformationReference, BitBias: bias})
	}

	if err := a.assignIDsAndPersist(target, tmpl, src.SourceName, regTime, created); err != nil {
		return nil, nil, err
	}

	a.logger.Info("signature registered", "label", label, "store", target.spec.Name, "source", src.SourceName, "variants_created", len(created))
	return created, warnings, nil
}

func (a *Analyzer) detectDuplicateWarnings(target namedStore, pending []fingerprint.Signature) ([]Warning, error) {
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

	existing, err := target.store.List()
	if err != nil {
		return nil, err
	}
	if len(existing) == 0 {
		return nil, nil
	}

	matches, _ := fingerprint.RankMatches(probe.Fingerprint, existing, a.cfg.MinOverlapFrames, a.cfg.MinCoverage, 1)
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
	target namedStore,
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

		err := target.store.AddBatch(sigs)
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

// AnalyzeFile extracts features from filePath and ranks up to topK matching signatures across all stores.
func (a *Analyzer) AnalyzeFile(ctx context.Context, filePath string, topK int) (AnalysisResult, error) {
	return a.AnalyzeFileStores(ctx, filePath, topK, nil)
}

// AnalyzeFileStores extracts features from filePath and ranks matches across the selected stores.
func (a *Analyzer) AnalyzeFileStores(ctx context.Context, filePath string, topK int, storeNames []string) (AnalysisResult, error) {
	totalStart := time.Now()
	selected, err := a.resolveReadStores(storeNames)
	if err != nil {
		return AnalysisResult{}, err
	}
	features, err := a.extractor.ExtractFromFile(ctx, filePath)
	if err != nil {
		return AnalysisResult{}, err
	}
	return a.scoreFeatures(features, topK, selected, totalStart)
}

// AnalyzeBytes extracts features from data and ranks up to topK matching signatures across all stores.
func (a *Analyzer) AnalyzeBytes(ctx context.Context, data []byte, topK int) (AnalysisResult, error) {
	return a.AnalyzeBytesStores(ctx, data, topK, nil)
}

// AnalyzeBytesStores extracts features from data and ranks matches across the selected stores.
func (a *Analyzer) AnalyzeBytesStores(ctx context.Context, data []byte, topK int, storeNames []string) (AnalysisResult, error) {
	totalStart := time.Now()
	selected, err := a.resolveReadStores(storeNames)
	if err != nil {
		return AnalysisResult{}, err
	}
	features, err := a.extractor.ExtractFromBytes(ctx, data)
	if err != nil {
		return AnalysisResult{}, err
	}
	return a.scoreFeatures(features, topK, selected, totalStart)
}

// ListSignatures returns all signatures from the single configured store.
func (a *Analyzer) ListSignatures() ([]fingerprint.Signature, error) {
	target, err := a.requireSingleStore()
	if err != nil {
		return nil, err
	}
	return target.store.List()
}

// ListEntries returns signatures across the selected stores (or all stores when storeNames is empty).
func (a *Analyzer) ListEntries(storeNames []string) ([]ListEntry, error) {
	selected, err := a.resolveReadStores(storeNames)
	if err != nil {
		return nil, err
	}
	entries := []ListEntry{}
	for _, ns := range selected {
		sigs, err := ns.store.List()
		if err != nil {
			return nil, err
		}
		for _, sig := range sigs {
			entries = append(entries, ListEntry{
				Store:     ns.spec.Name,
				Signature: sig,
			})
		}
	}
	return entries, nil
}

// Close releases underlying resources for all loaded stores.
func (a *Analyzer) Close() error {
	var firstErr error
	for _, ns := range a.stores {
		if ns.store == nil {
			continue
		}
		if err := ns.store.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// RemoveSignature deletes the signature with the given id from the single configured store.
func (a *Analyzer) RemoveSignature(id string) error {
	target, err := a.requireSingleStore()
	if err != nil {
		return err
	}
	return target.store.Remove(id)
}

// RemoveSignatureFromStore deletes id from the named worker target store.
func (a *Analyzer) RemoveSignatureFromStore(storeName, id string) error {
	target, err := a.resolveWriteStoreWorker(storeName)
	if err != nil {
		return err
	}
	return target.store.Remove(id)
}

// RemoveByLabel deletes all signatures matching label from the single configured store.
func (a *Analyzer) RemoveByLabel(label string) ([]string, error) {
	target, err := a.requireSingleStore()
	if err != nil {
		return nil, err
	}
	return target.store.RemoveByLabel(label)
}

// RemoveByLabelFromStore deletes all signatures matching label from the named worker target store.
func (a *Analyzer) RemoveByLabelFromStore(storeName, label string) ([]string, error) {
	target, err := a.resolveWriteStoreWorker(storeName)
	if err != nil {
		return nil, err
	}
	return target.store.RemoveByLabel(label)
}

func (a *Analyzer) requireSingleStore() (namedStore, error) {
	if len(a.stores) != 1 {
		return namedStore{}, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("operation requires exactly 1 --store, got %d", len(a.stores)))
	}
	return a.stores[0], nil
}

func (a *Analyzer) resolveWriteStoreWorker(name string) (namedStore, error) {
	if name == "" {
		if len(a.stores) != 1 {
			return namedStore{}, serrors.New(serrors.CodeInvalidRequest, "worker operation requires 'store' when multiple stores are loaded")
		}
		return a.stores[0], nil
	}
	idx, ok := a.storeByName[name]
	if !ok {
		return namedStore{}, serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("unknown store %q", name))
	}
	return a.stores[idx], nil
}

func (a *Analyzer) resolveReadStores(names []string) ([]namedStore, error) {
	if len(names) == 0 {
		return a.stores, nil
	}
	selected := make([]namedStore, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		idx, ok := a.storeByName[name]
		if !ok {
			return nil, serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("unknown store %q", name))
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		selected = append(selected, a.stores[idx])
	}
	return selected, nil
}

// Export writes all signatures from the store into outPath atomically using outFormat.
func (a *Analyzer) Export(outPath string, outFormat store.Format, overwrite bool) (int, error) {
	target, err := a.requireSingleStore()
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(outPath) == "" {
		return 0, serrors.New(serrors.CodeInvalidInput, "export requires --out path")
	}
	if _, err := store.ParseFormat(string(outFormat)); err != nil {
		return 0, err
	}

	absSrc, errSrc := filepath.Abs(target.spec.Path)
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

	sigs, err := target.store.List()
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
	target, err := a.requireSingleStore()
	if err != nil {
		return 0, 0, err
	}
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

	sigs, err := store.ReadOnlySignatures(inPath, inFormat)
	if err != nil {
		return 0, 0, err
	}
	if len(sigs) == 0 {
		return 0, 0, nil
	}

	if onConflict == "skip" {
		return target.store.AddSkipExisting(sigs)
	}
	if err := target.store.AddBatch(sigs); err != nil {
		return 0, 0, err
	}
	return len(sigs), 0, nil
}

func (a *Analyzer) scoreFeatures(features audio.Features, topK int, selected []namedStore, totalStart time.Time) (AnalysisResult, error) {
	if topK < 1 {
		topK = a.cfg.TopK
	}

	var allEntries []fingerprint.StoreSignature
	for _, ns := range selected {
		var sigs []fingerprint.Signature
		if ns.isReadOnly {
			sigs = ns.readOnlySigs
		} else {
			var err error
			sigs, err = ns.store.List()
			if err != nil {
				return AnalysisResult{}, err
			}
		}
		for _, sig := range sigs {
			allEntries = append(allEntries, fingerprint.StoreSignature{
				Store:     ns.spec.Name,
				Signature: sig,
			})
		}
	}

	fpFrames := len(features.Fingerprint)
	sufficient := fingerprint.InformativeFrames(features.Fingerprint) >= a.cfg.MinOverlapFrames

	matchStart := time.Now()
	matches := []fingerprint.StoreMatch{}
	var distinctMargin *float64
	if sufficient {
		matches, distinctMargin = fingerprint.RankStoreSignatures(
			features.Fingerprint,
			allEntries,
			a.cfg.MinOverlapFrames,
			a.cfg.MinCoverage,
			topK,
		)
	}
	matchMs := math.Round((float64(time.Since(matchStart).Microseconds())/1000.0)*100) / 100
	totalMs := math.Round((float64(time.Since(totalStart).Microseconds())/1000.0)*100) / 100

	var topMatch *fingerprint.StoreMatch
	maxSim := 0.0
	if len(matches) > 0 {
		m := matches[0]
		topMatch = &m
		maxSim = m.Similarity
	}

	var logMargin any // the value, not the pointer address; nil when no other label scored
	if distinctMargin != nil {
		logMargin = *distinctMargin
	}
	a.logger.Info(
		"audio analyzed",
		"max_similarity", maxSim,
		"distinct_margin", logMargin,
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
