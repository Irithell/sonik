package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Irithell/sonik/internal/config"
	serrors "github.com/Irithell/sonik/internal/errors"
)

// Metadata describes properties of the decoded PCM stream.
type Metadata struct {
	AnalyzedDurationSeconds float64 `json:"analyzed_duration_seconds"`
	SizeBytes               int64   `json:"size_bytes"`
	SampleRate              int     `json:"sample_rate"`
	Channels                int     `json:"channels"`
	Truncated               bool    `json:"truncated"`
}

// ExtractionTimings records decode and fingerprint durations in milliseconds.
type ExtractionTimings struct {
	DecodeAndAcoustics float64 `json:"decode_and_acoustics"`
	Fingerprint        float64 `json:"fingerprint"`
}

// Features bundles decoded [Metadata], [AcousticSignals], and Chromaprint sub-fingerprints.
type Features struct {
	Metadata    Metadata
	Acoustics   AcousticSignals
	Fingerprint []uint32
	TimingsMs   ExtractionTimings
}

type fpcalcResponse struct {
	Duration    float64  `json:"duration"`
	Fingerprint []uint32 `json:"fingerprint"`
}

// FeatureExtractor defines audio decoding and fingerprint extraction operations.
type FeatureExtractor interface {
	ExtractFromFile(ctx context.Context, filePath string) (Features, error)
	ExtractFromBytes(ctx context.Context, data []byte) (Features, error)
	ExtractPitchShiftedFromFile(ctx context.Context, filePath string, semitones float64) ([]uint32, error)
	ExtractPitchShiftedFromBytes(ctx context.Context, data []byte, semitones float64) ([]uint32, error)
}

// Extractor runs bounded-concurrency ffmpeg decoding and fpcalc fingerprinting.
type Extractor struct {
	cfg config.Config
	sem chan struct{}
}

// NewExtractor returns an [Extractor] bounded by cfg.MaxConcurrency.
func NewExtractor(cfg config.Config) *Extractor {
	return &Extractor{
		cfg: cfg,
		sem: make(chan struct{}, cfg.MaxConcurrency),
	}
}

// ExtractFromFile decodes filePath and returns its [Features].
func (e *Extractor) ExtractFromFile(ctx context.Context, filePath string) (Features, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return Features{}, serrors.Wrap(serrors.CodeInvalidInput, "cannot access input audio file", err)
	}
	if info.IsDir() {
		return Features{}, serrors.New(serrors.CodeInvalidInput, "input path is a directory")
	}
	if info.Size() == 0 {
		return Features{}, serrors.New(serrors.CodeInvalidInput, "input audio file is empty")
	}
	if e.cfg.MaxInputBytes > 0 && info.Size() > e.cfg.MaxInputBytes {
		return Features{}, serrors.New(
			serrors.CodeInvalidInput,
			fmt.Sprintf("input file exceeds max_input_bytes (%d > %d)", info.Size(), e.cfg.MaxInputBytes),
		)
	}

	return e.runBounded(ctx, func(runCtx context.Context) (Features, error) {
		return e.extractInternal(runCtx, filePath, nil, info.Size(), 0)
	})
}

// ExtractFromBytes decodes data from stdin and returns its [Features].
func (e *Extractor) ExtractFromBytes(ctx context.Context, data []byte) (Features, error) {
	size := int64(len(data))
	if size == 0 {
		return Features{}, serrors.New(serrors.CodeInvalidInput, "input audio buffer is empty")
	}
	if e.cfg.MaxInputBytes > 0 && size > e.cfg.MaxInputBytes {
		return Features{}, serrors.New(
			serrors.CodeInvalidInput,
			fmt.Sprintf("input buffer exceeds max_input_bytes (%d > %d)", size, e.cfg.MaxInputBytes),
		)
	}

	return e.runBounded(ctx, func(runCtx context.Context) (Features, error) {
		return e.extractInternal(runCtx, "pipe:0", data, size, 0)
	})
}

// ExtractPitchShiftedFromFile decodes filePath shifted by semitones and returns its sub-fingerprints.
func (e *Extractor) ExtractPitchShiftedFromFile(ctx context.Context, filePath string, semitones float64) ([]uint32, error) {
	if semitones == 0 {
		features, err := e.ExtractFromFile(ctx, filePath)
		if err != nil {
			return nil, err
		}
		return features.Fingerprint, nil
	}

	info, err := os.Stat(filePath)
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeInvalidInput, "cannot access input audio file", err)
	}

	features, err := e.runBounded(ctx, func(runCtx context.Context) (Features, error) {
		return e.extractInternal(runCtx, filePath, nil, info.Size(), semitones)
	})
	if err != nil {
		return nil, err
	}
	return features.Fingerprint, nil
}

// ExtractPitchShiftedFromBytes decodes data shifted by semitones and returns its sub-fingerprints.
func (e *Extractor) ExtractPitchShiftedFromBytes(ctx context.Context, data []byte, semitones float64) ([]uint32, error) {
	if semitones == 0 {
		features, err := e.ExtractFromBytes(ctx, data)
		if err != nil {
			return nil, err
		}
		return features.Fingerprint, nil
	}

	size := int64(len(data))
	if size == 0 {
		return nil, serrors.New(serrors.CodeInvalidInput, "input audio buffer is empty")
	}
	if e.cfg.MaxInputBytes > 0 && size > e.cfg.MaxInputBytes {
		return nil, serrors.New(
			serrors.CodeInvalidInput,
			fmt.Sprintf("input buffer exceeds max_input_bytes (%d > %d)", size, e.cfg.MaxInputBytes),
		)
	}

	features, err := e.runBounded(ctx, func(runCtx context.Context) (Features, error) {
		return e.extractInternal(runCtx, "pipe:0", data, size, semitones)
	})
	if err != nil {
		return nil, err
	}
	return features.Fingerprint, nil
}

func (e *Extractor) runBounded(
	ctx context.Context,
	fn func(context.Context) (Features, error),
) (Features, error) {
	select {
	case e.sem <- struct{}{}:
		defer func() { <-e.sem }()
	case <-ctx.Done():
		return Features{}, serrors.Wrap(serrors.CodeProcessTimeout, "context cancelled while waiting for worker slot", ctx.Err())
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if e.cfg.ProcessTimeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, e.cfg.ProcessTimeout)
		defer cancel()
	}

	return fn(runCtx)
}

func (e *Extractor) extractInternal(
	ctx context.Context,
	inputArg string,
	stdinBytes []byte,
	sizeBytes int64,
	pitchSemitones float64,
) (Features, error) {
	decodeStart := time.Now()
	pcm, truncated, err := e.decodePCM(ctx, inputArg, stdinBytes, pitchSemitones)
	if err != nil {
		return Features{}, err
	}

	acoustics := ComputeAcousticsFromPCM16(pcm, e.cfg.SilenceFloorDB)
	decodeMs := roundTo(float64(time.Since(decodeStart).Microseconds())/1000.0, 2)

	fpStart := time.Now()
	fingerprint, err := e.fingerprintPCM(ctx, pcm)
	if err != nil {
		return Features{}, err
	}
	fpMs := roundTo(float64(time.Since(fpStart).Microseconds())/1000.0, 2)

	analyzedSeconds := roundTo(float64(len(pcm)/2)/float64(SampleRateHZ), 2)

	return Features{
		Metadata: Metadata{
			AnalyzedDurationSeconds: analyzedSeconds,
			SizeBytes:               sizeBytes,
			SampleRate:              SampleRateHZ,
			Channels:                1,
			Truncated:               truncated,
		},
		Acoustics:   acoustics,
		Fingerprint: fingerprint,
		TimingsMs: ExtractionTimings{
			DecodeAndAcoustics: decodeMs,
			Fingerprint:        fpMs,
		},
	}, nil
}

func (e *Extractor) decodePCM(
	ctx context.Context,
	inputArg string,
	stdinBytes []byte,
	pitchSemitones float64,
) ([]byte, bool, error) {
	args := []string{
		"-hide_banner",
		"-loglevel", "error",
	}

	var probeLimit float64
	if e.cfg.MaxAnalyzeSeconds > 0 {
		probeLimit = e.cfg.MaxAnalyzeSeconds + 0.05
		args = append(args, "-t", strconv.FormatFloat(probeLimit, 'f', 3, 64))
	}

	args = append(args, "-i", inputArg)

	if pitchSemitones != 0 {
		factor := math.Pow(2, pitchSemitones/12.0)
		invFactor := 1.0 / factor
		filter := fmt.Sprintf("asetrate=48000*%.6f,aresample=48000,atempo=%.6f", factor, invFactor)
		args = append(args, "-af", filter)
	}

	args = append(args,
		"-vn",
		"-ar", strconv.Itoa(SampleRateHZ),
		"-ac", "1",
		"-f", "s16le",
		"pipe:1",
	)

	cmd := exec.CommandContext(ctx, e.cfg.FFmpegPath, args...)
	configureCommandGroup(cmd)
	if stdinBytes != nil {
		cmd.Stdin = bytes.NewReader(stdinBytes)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, false, serrors.Wrap(serrors.CodeProcessTimeout, "ffmpeg timed out", err)
		}
		var execErr *exec.Error
		if errors.As(err, &execErr) {
			return nil, false, serrors.Wrap(serrors.CodeDependencyMissing, "ffmpeg binary not found", err)
		}
		errMsg := strings.TrimSpace(stderr.String())
		if strings.Contains(errMsg, "does not contain any stream") || strings.Contains(errMsg, "Output file does not contain") {
			return nil, false, serrors.Wrap(serrors.CodeNoAudioStream, "input has no audio stream", err)
		}
		return nil, false, serrors.Wrap(serrors.CodeExtractionFailed, fmt.Sprintf("ffmpeg failed: %s", errMsg), err)
	}

	pcm := stdout.Bytes()
	if len(pcm) == 0 {
		return nil, false, serrors.New(serrors.CodeNoAudioStream, "decoded PCM stream is empty")
	}

	truncated := false
	if e.cfg.MaxAnalyzeSeconds > 0 {
		maxBytes := int(e.cfg.MaxAnalyzeSeconds*float64(SampleRateHZ)) * 2
		if len(pcm) > maxBytes {
			pcm = pcm[:maxBytes]
			truncated = true
		}
	}

	return pcm, truncated, nil
}

func (e *Extractor) fingerprintPCM(ctx context.Context, pcm []byte) ([]uint32, error) {
	args := []string{
		"-raw",
		"-json",
		"-rate", strconv.Itoa(SampleRateHZ),
		"-channels", "1",
		"-format", "s16le",
	}
	if e.cfg.MaxAnalyzeSeconds > 0 {
		args = append(args, "-length", strconv.FormatFloat(e.cfg.MaxAnalyzeSeconds, 'f', 2, 64))
	}
	args = append(args, "-")

	cmd := exec.CommandContext(ctx, e.cfg.FpcalcPath, args...)
	configureCommandGroup(cmd)
	cmd.Stdin = bytes.NewReader(pcm)

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, serrors.Wrap(serrors.CodeProcessTimeout, "fpcalc timed out", err)
		}
		var execErr *exec.Error
		if errors.As(err, &execErr) {
			return nil, serrors.Wrap(serrors.CodeDependencyMissing, "fpcalc binary not found", err)
		}
		errMsg := strings.TrimSpace(stderr.String())
		if strings.Contains(errMsg, "Empty fingerprint") {
			return []uint32{}, nil
		}
		return nil, serrors.Wrap(serrors.CodeFingerprintFailed, fmt.Sprintf("fpcalc failed: %s", errMsg), err)
	}

	var resp fpcalcResponse
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		return nil, serrors.Wrap(serrors.CodeFingerprintFailed, "failed to parse fpcalc JSON output", err)
	}

	return resp.Fingerprint, nil
}
