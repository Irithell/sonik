// Command sonik provides CLI subcommands and a stdio JSON worker for audio
// fingerprinting and PCM signal extraction.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Irithell/sonik/internal/config"
	"github.com/Irithell/sonik/internal/engine"
	serrors "github.com/Irithell/sonik/internal/errors"
)

const repoSlug = "Irithell/sonik"

// version is set at build time via -ldflags "-X main.version=v0.1.1".
var version = "dev"

type cliResponse struct {
	OK    bool           `json:"ok"`
	Data  any            `json:"data,omitempty"`
	Error *cliErrorEntry `json:"error,omitempty"`
}

type cliErrorEntry struct {
	Code    serrors.Code `json:"code"`
	Message string       `json:"message"`
}

type workerRequest struct {
	ID          string    `json:"id,omitempty"`
	Op          string    `json:"op"`
	FilePath    string    `json:"file_path,omitempty"`
	AudioBase64 string    `json:"audio_base64,omitempty"`
	Label       string    `json:"label,omitempty"`
	SignatureID string    `json:"signature_id,omitempty"`
	PitchShifts []float64 `json:"pitch_shifts,omitempty"`
	TopK        int       `json:"top_k,omitempty"`
}

type workerResponse struct {
	ID    string         `json:"id,omitempty"`
	OK    bool           `json:"ok"`
	Data  any            `json:"data,omitempty"`
	Error *cliErrorEntry `json:"error,omitempty"`
}

type githubRelease struct {
	TagName string `json:"tag_name"`
}

func main() {
	if len(os.Args) < 2 {
		printHelp()
		return
	}

	subcommand := os.Args[1]
	args := os.Args[2:]
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	var err error
	switch subcommand {
	case "help", "--help", "-h":
		printHelp()
		return
	case "version", "--version", "-v":
		writeJSON(os.Stdout, cliResponse{
			OK: true,
			Data: map[string]string{
				"version": version,
				"os":      runtime.GOOS,
				"arch":    runtime.GOARCH,
			},
		})
		return
	case "update", "--update":
		err = runUpdate()
	case "doctor":
		err = runDoctor(cfg, args)
	case "analyze":
		err = runAnalyze(cfg, logger, args)
	case "register":
		err = runRegister(cfg, logger, args)
	case "list":
		err = runList(cfg, logger, args)
	case "remove":
		err = runRemove(cfg, logger, args)
	case "worker":
		err = runWorker(cfg, logger, args)
	default:
		err = serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("unknown subcommand: %s", subcommand))
	}

	if err != nil {
		code := serrors.ExtractCode(err)
		writeJSON(os.Stdout, cliResponse{
			OK: false,
			Error: &cliErrorEntry{
				Code:    code,
				Message: err.Error(),
			},
		})
		os.Exit(1)
	}
}

func printHelp() {
	fmt.Printf(`
                  _  _
  ___  ___  _ __ (_)| | __
 / __|/ _ \| '_ \| || |/ /
 \__ \ (_) | | | | ||   <
 |___/\___/|_| |_|_||_|\_\

sonik - Chromaprint Audio Fingerprinting & PCM Signal Extraction
Version: %s (%s/%s)

USAGE:
    sonik <COMMAND> [FLAGS] [ARGS...]

COMMANDS:
    register [flags] --label <name> <file>   Register a reference audio signature
    analyze  [flags] <file | ->              Analyze audio and return ranked matches + signals
    list     [flags]                         List all registered signatures
    remove   [flags] --id <id>               Remove a signature by ID
    worker   [flags]                         Run persistent JSON-lines worker on stdin/stdout
    doctor   [flags]                         Verify ffmpeg, fpcalc, and store directory access
    update                                   Download and install the latest sonik release
    version                                  Print version information as JSON
    help                                     Print this help message

COMMON FLAGS:
    --store <path>          Signature store JSON path (default: sonik-signatures.json)
    --ffmpeg <path>         Path to ffmpeg binary (default: ffmpeg)
    --fpcalc <path>         Path to fpcalc binary (default: fpcalc)
    --concurrency <n>       Max concurrent media subprocesses (default: CPU count)
    --max-seconds <sec>     Max decoded seconds per input, 0 for unlimited (default: 60)
    --max-bytes <bytes>     Max input size in bytes, 0 for unlimited (default: 26214400)
    --timeout-ms <ms>       Subprocess timeout in ms, 0 for unlimited (default: 15000)
    --min-overlap <frames>  Minimum overlapping Chromaprint frames (default: 8)
    --silence-floor <dB>    Silence floor in dB for jump calculation (default: -50)
    --top-k <n>             Max ranked matches returned (default: 5)

EXAMPLES:
    sonik register --label alert-sample --pitch-shifts -2,0,2 ./reference.ogg
    sonik analyze ./input.ogg
    cat ./input.ogg | sonik analyze -
    sonik worker --concurrency 4
    sonik doctor
    sonik update
`, version, runtime.GOOS, runtime.GOARCH)
}

func bindCommonFlags(fs *flag.FlagSet, cfg *config.Config) {
	fs.StringVar(&cfg.StorePath, "store", cfg.StorePath, "path to signature store JSON file")
	fs.StringVar(&cfg.FFmpegPath, "ffmpeg", cfg.FFmpegPath, "path to ffmpeg binary")
	fs.StringVar(&cfg.FpcalcPath, "fpcalc", cfg.FpcalcPath, "path to fpcalc binary")
	fs.IntVar(&cfg.MaxConcurrency, "concurrency", cfg.MaxConcurrency, "maximum concurrent media subprocesses")
	fs.Float64Var(&cfg.MaxAnalyzeSeconds, "max-seconds", cfg.MaxAnalyzeSeconds, "maximum seconds to decode per audio (0 for unlimited)")
	fs.Int64Var(&cfg.MaxInputBytes, "max-bytes", cfg.MaxInputBytes, "maximum input size in bytes (0 for unlimited)")
	fs.IntVar(&cfg.MinOverlapFrames, "min-overlap", cfg.MinOverlapFrames, "minimum overlapping fingerprint frames")
	fs.Float64Var(&cfg.SilenceFloorDB, "silence-floor", cfg.SilenceFloorDB, "silence floor threshold in dB")
	timeoutMs := int(cfg.ProcessTimeout / time.Millisecond)
	fs.IntVar(&timeoutMs, "timeout-ms", timeoutMs, "subprocess timeout in milliseconds (0 for unlimited)")
	cfg.ProcessTimeout = time.Duration(timeoutMs) * time.Millisecond
}

func runDoctor(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, &cfg)
	if err := fs.Parse(args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid doctor flags", err)
	}

	ffmpegPath, ffmpegErr := exec.LookPath(cfg.FFmpegPath)
	fpcalcPath, fpcalcErr := exec.LookPath(cfg.FpcalcPath)

	storeDir := filepath.Dir(cfg.StorePath)
	storeWritable := true
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		storeWritable = false
	} else if tmp, err := os.CreateTemp(storeDir, ".sonik-doctor-*"); err != nil {
		storeWritable = false
	} else {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}

	ok := ffmpegErr == nil && fpcalcErr == nil && storeWritable
	data := map[string]any{
		"version":        version,
		"os":             runtime.GOOS,
		"arch":           runtime.GOARCH,
		"ffmpeg_found":   ffmpegErr == nil,
		"ffmpeg_path":    ffmpegPath,
		"fpcalc_found":   fpcalcErr == nil,
		"fpcalc_path":    fpcalcPath,
		"store_path":     cfg.StorePath,
		"store_writable": storeWritable,
	}

	if !ok {
		return serrors.New(serrors.CodeDependencyMissing, fmt.Sprintf("doctor check failed: ffmpeg_found=%v fpcalc_found=%v store_writable=%v", ffmpegErr == nil, fpcalcErr == nil, storeWritable))
	}

	writeJSON(os.Stdout, cliResponse{OK: true, Data: data})
	return nil
}

func runUpdate() error {
	client := &http.Client{Timeout: 30 * time.Second}
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repoSlug)
	req, err := http.NewRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "failed to create release check request", err)
	}
	req.Header.Set("User-Agent", "sonik-updater")

	resp, err := client.Do(req)
	if err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "failed to query latest release", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("release API returned status %d", resp.StatusCode))
	}

	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "failed to decode release metadata", err)
	}

	if rel.TagName == version {
		writeJSON(os.Stdout, cliResponse{
			OK: true,
			Data: map[string]any{
				"updated": false,
				"version": version,
			},
		})
		return nil
	}

	assetName := fmt.Sprintf("sonik-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}

	baseDownload := fmt.Sprintf("https://github.com/%s/releases/download/%s", repoSlug, rel.TagName)
	checksumBytes, err := downloadBytes(client, baseDownload+"/checksums.sha256")
	if err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "failed to download checksums.sha256", err)
	}

	expectedHash := parseChecksumForAsset(string(checksumBytes), assetName)
	if expectedHash == "" {
		return serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("checksum not found for %s", assetName))
	}

	binaryBytes, err := downloadBytes(client, baseDownload+"/"+assetName)
	if err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, fmt.Sprintf("failed to download %s", assetName), err)
	}

	sum := sha256.Sum256(binaryBytes)
	actualHash := hex.EncodeToString(sum[:])
	if actualHash != expectedHash {
		return serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("checksum mismatch for %s", assetName))
	}

	exePath, err := os.Executable()
	if err != nil {
		return serrors.Wrap(serrors.CodeStoreIO, "failed to locate current executable", err)
	}
	exePath, err = filepath.EvalSymlinks(exePath)
	if err != nil {
		return serrors.Wrap(serrors.CodeStoreIO, "failed to resolve executable symlink", err)
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(exePath), ".sonik-update-*")
	if err != nil {
		return serrors.Wrap(serrors.CodeStoreIO, "failed to create temporary update binary", err)
	}
	tmpPath := tmpFile.Name()

	if _, err := tmpFile.Write(binaryBytes); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return serrors.Wrap(serrors.CodeStoreIO, "failed to write update binary", err)
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return serrors.Wrap(serrors.CodeStoreIO, "failed to mark update binary executable", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return serrors.Wrap(serrors.CodeStoreIO, "failed to close update binary", err)
	}

	if err := os.Rename(tmpPath, exePath); err != nil {
		_ = os.Remove(tmpPath)
		return serrors.Wrap(serrors.CodeStoreIO, "failed to replace executable", err)
	}

	writeJSON(os.Stdout, cliResponse{
		OK: true,
		Data: map[string]any{
			"updated":          true,
			"previous_version": version,
			"new_version":      rel.TagName,
			"path":             exePath,
		},
	})
	return nil
}

func downloadBytes(client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "sonik-updater")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

func parseChecksumForAsset(checksums string, assetName string) string {
	for _, line := range strings.Split(checksums, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == assetName {
			return fields[0]
		}
	}
	return ""
}

func runAnalyze(cfg config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, &cfg)
	topK := cfg.TopK
	fs.IntVar(&topK, "top-k", topK, "maximum ranked matches to return")

	if err := fs.Parse(args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid analyze flags", err)
	}

	analyzer, err := engine.New(cfg, logger)
	if err != nil {
		return err
	}

	target := fs.Arg(0)
	if target == "" {
		return serrors.New(serrors.CodeInvalidInput, "missing audio file path or '-' for stdin")
	}

	ctx := context.Background()
	var result engine.AnalysisResult
	if target == "-" {
		raw, readErr := io.ReadAll(os.Stdin)
		if readErr != nil {
			return serrors.Wrap(serrors.CodeInvalidInput, "failed to read audio from stdin", readErr)
		}
		result, err = analyzer.AnalyzeBytes(ctx, raw, topK)
	} else {
		result, err = analyzer.AnalyzeFile(ctx, target, topK)
	}
	if err != nil {
		return err
	}

	writeJSON(os.Stdout, cliResponse{OK: true, Data: result})
	return nil
}

func runRegister(cfg config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("register", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, &cfg)

	var label string
	var pitchList string
	fs.StringVar(&label, "label", "", "signature label")
	fs.StringVar(&pitchList, "pitch-shifts", "0", "comma-separated pitch shifts in semitones")

	if err := fs.Parse(args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid register flags", err)
	}

	target := fs.Arg(0)
	if target == "" {
		return serrors.New(serrors.CodeInvalidInput, "missing audio file path")
	}

	shifts, err := parsePitchShifts(pitchList)
	if err != nil {
		return serrors.Wrap(serrors.CodeInvalidInput, "invalid pitch-shifts list", err)
	}

	analyzer, err := engine.New(cfg, logger)
	if err != nil {
		return err
	}

	created, err := analyzer.RegisterFile(context.Background(), target, label, engine.RegisterOptions{
		PitchShiftsSemitones: shifts,
	})
	if err != nil {
		return err
	}

	writeJSON(os.Stdout, cliResponse{OK: true, Data: created})
	return nil
}

func runList(cfg config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, &cfg)

	if err := fs.Parse(args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid list flags", err)
	}

	analyzer, err := engine.New(cfg, logger)
	if err != nil {
		return err
	}

	items, err := analyzer.ListSignatures()
	if err != nil {
		return err
	}

	writeJSON(os.Stdout, cliResponse{OK: true, Data: items})
	return nil
}

func runRemove(cfg config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, &cfg)

	var id string
	fs.StringVar(&id, "id", "", "signature ID to remove")

	if err := fs.Parse(args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid remove flags", err)
	}
	if id == "" {
		return serrors.New(serrors.CodeInvalidInput, "missing --id flag")
	}

	analyzer, err := engine.New(cfg, logger)
	if err != nil {
		return err
	}

	if err := analyzer.RemoveSignature(id); err != nil {
		return err
	}

	writeJSON(os.Stdout, cliResponse{OK: true, Data: map[string]string{"removed_id": id}})
	return nil
}

func runWorker(cfg config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, &cfg)

	if err := fs.Parse(args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid worker flags", err)
	}

	analyzer, err := engine.New(cfg, logger)
	if err != nil {
		return err
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 1024*1024), 64*1024*1024)

	var outMu sync.Mutex
	var wg sync.WaitGroup

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var req workerRequest
		if unmarshalErr := json.Unmarshal([]byte(line), &req); unmarshalErr != nil {
			outMu.Lock()
			writeJSON(os.Stdout, workerResponse{
				OK: false,
				Error: &cliErrorEntry{
					Code:    serrors.CodeInvalidRequest,
					Message: "invalid JSON request",
				},
			})
			outMu.Unlock()
			continue
		}

		wg.Add(1)
		go func(r workerRequest) {
			defer wg.Done()
			resp := handleWorkerRequest(context.Background(), analyzer, r)
			outMu.Lock()
			writeJSON(os.Stdout, resp)
			outMu.Unlock()
		}(req)
	}

	wg.Wait()
	if scanErr := scanner.Err(); scanErr != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "worker stdin read failed", scanErr)
	}
	return nil
}

func handleWorkerRequest(ctx context.Context, analyzer *engine.Analyzer, req workerRequest) workerResponse {
	var data any
	var err error

	switch req.Op {
	case "analyze":
		if req.AudioBase64 != "" {
			var raw []byte
			raw, err = base64.StdEncoding.DecodeString(req.AudioBase64)
			if err != nil {
				err = serrors.Wrap(serrors.CodeInvalidInput, "invalid audio_base64 payload", err)
			} else {
				data, err = analyzer.AnalyzeBytes(ctx, raw, req.TopK)
			}
		} else if req.FilePath != "" {
			data, err = analyzer.AnalyzeFile(ctx, req.FilePath, req.TopK)
		} else {
			err = serrors.New(serrors.CodeInvalidInput, "analyze requires file_path or audio_base64")
		}
	case "register":
		data, err = analyzer.RegisterFile(ctx, req.FilePath, req.Label, engine.RegisterOptions{
			PitchShiftsSemitones: req.PitchShifts,
		})
	case "list":
		data, err = analyzer.ListSignatures()
	case "remove":
		if req.SignatureID == "" {
			err = serrors.New(serrors.CodeInvalidInput, "remove requires signature_id")
		} else {
			err = analyzer.RemoveSignature(req.SignatureID)
			if err == nil {
				data = map[string]string{"removed_id": req.SignatureID}
			}
		}
	default:
		err = serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("unknown worker op: %s", req.Op))
	}

	if err != nil {
		return workerResponse{
			ID: req.ID,
			OK: false,
			Error: &cliErrorEntry{
				Code:    serrors.ExtractCode(err),
				Message: err.Error(),
			},
		}
	}

	return workerResponse{
		ID:   req.ID,
		OK:   true,
		Data: data,
	}
}

func parsePitchShifts(raw string) ([]float64, error) {
	parts := strings.Split(raw, ",")
	shifts := make([]float64, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		val, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return nil, err
		}
		shifts = append(shifts, val)
	}
	return shifts, nil
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
