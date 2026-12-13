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
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Irithell/sonik/internal/audiofiles"
	"github.com/Irithell/sonik/internal/config"
	"github.com/Irithell/sonik/internal/engine"
	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/store"
)

const repoSlug = "Irithell/sonik"

// Build metadata variables injected via -ldflags.
var (
	version = "dev"
	commit  = "unknown"
	builtAt = "unknown"
	// updateMode "managed" marks a build shipped by a package manager: sonik update must not
	// replace a binary that the package manager owns. packageManager names it for the hint.
	updateMode     = ""
	packageManager = ""
)

// packageManagerUpgrade maps packageManager to the command that updates sonik.
var packageManagerUpgrade = map[string]string{
	"homebrew": "brew upgrade sonik",
	"scoop":    "scoop update sonik",
	"winget":   "winget upgrade Irithell.Sonik",
	"termux":   "pkg upgrade sonik",
	"aur":      "yay -Syu sonik",
	"docker":   "docker pull ghcr.io/irithell/sonik",
}

// updateModeName reports "managed" for package manager builds and "self" otherwise.
func updateModeName(mode string) string {
	if mode == "managed" {
		return "managed"
	}
	return "self"
}

// managedUpdateError returns ERR_UPDATE_MANAGED for package manager builds, or nil when
// sonik may replace its own binary.
func managedUpdateError(mode, manager, goos string) error {
	if updateModeName(mode) != "managed" {
		return nil
	}
	if cmd, ok := packageManagerUpgrade[manager]; ok {
		return serrors.New(serrors.CodeUpdateManaged, fmt.Sprintf("sonik was installed by %s; update it with: %s", manager, cmd))
	}
	// Release -managed assets carry no package manager name; only the Windows one is used by Scoop and winget.
	if goos == "windows" {
		return serrors.New(serrors.CodeUpdateManaged, "sonik was installed by a package manager; update it with that package manager (for example: scoop update sonik, or winget upgrade Irithell.Sonik)")
	}
	return serrors.New(serrors.CodeUpdateManaged, "sonik was installed by a package manager; update it with the package manager that installed it")
}

type cliResponse struct {
	OK       bool             `json:"ok"`
	Data     any              `json:"data,omitempty"`
	Warnings []engine.Warning `json:"warnings,omitempty"`
	Error    *cliErrorEntry   `json:"error,omitempty"`
}

type cliErrorEntry struct {
	Code    serrors.Code `json:"code"`
	Message string       `json:"message"`
}

type workerRequest struct {
	ID          string    `json:"id,omitempty"`
	Op          string    `json:"op"`
	Store       string    `json:"store,omitempty"`
	Stores      []string  `json:"stores,omitempty"`
	FilePath    string    `json:"file_path,omitempty"`
	AudioBase64 string    `json:"audio_base64,omitempty"`
	Label       string    `json:"label,omitempty"`
	SignatureID string    `json:"signature_id,omitempty"`
	IDPattern   string    `json:"id_pattern,omitempty"`
	PitchShifts []float64 `json:"pitch_shifts,omitempty"`
	TopK        int       `json:"top_k,omitempty"`
}

type workerResponse struct {
	ID       string           `json:"id,omitempty"`
	OK       bool             `json:"ok"`
	Data     any              `json:"data,omitempty"`
	Warnings []engine.Warning `json:"warnings,omitempty"`
	Error    *cliErrorEntry   `json:"error,omitempty"`
}

type githubRelease struct {
	TagName string `json:"tag_name"`
}

func main() {
	if len(os.Args) < 2 {
		printHelp()
		return
	}

	all := hoistLeadingFlags(os.Args[1:])
	subcommand := all[0]
	args := all[1:]
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	var err error
	switch subcommand {
	case "help", "--help", "-h":
		printHelp()
		return
	case "version", "--version", "-v":
		err = runVersion(&cfg, args)
		if err == nil {
			return
		}
	case "update", "--update":
		err = runUpdateCLI(&cfg, args)
	case "completions":
		err = runCompletions(args, os.Stdout)
	case "doctor":
		err = runDoctor(&cfg, args)
	case "analyze":
		err = runAnalyze(&cfg, logger, args)
	case "register":
		err = runRegister(&cfg, logger, args)
	case "list":
		err = runList(&cfg, logger, args)
	case "remove":
		err = runRemove(&cfg, logger, args)
	case "export":
		err = runExport(&cfg, logger, args)
	case "import":
		err = runImport(&cfg, logger, args)
	case "compare":
		err = runCompare(&cfg, args)
	case "calibrate":
		err = runCalibrate(&cfg, logger, args)
	case "worker":
		err = runWorker(&cfg, logger, args)
	default:
		err = serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("unknown subcommand: %s", subcommand))
	}

	if errors.Is(err, errHelpShown) {
		return
	}
	if errors.Is(err, errBatchFailed) {
		os.Exit(1)
	}
	if err != nil {
		code := serrors.ExtractCode(err)
		writeJSON(os.Stdout, cliResponse{
			OK: false,
			Error: &cliErrorEntry{
				Code:    code,
				Message: err.Error(),
			},
		}, cfg.Pretty)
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
    remove   [flags] (--id <id> | --label <name>)  Remove signatures by ID or label
    export   [flags] --out <path>            Export store signatures to JSON, JSONL, or SQLite
    import   [flags] --in <path>             Import signatures from JSON, JSONL, or SQLite
    compare  [flags] --a <path> --b <path>   Compare signatures in store A against store B
    calibrate [flags] --positives <dir> --negatives <dir>  Optimize threshold across audio sets
    worker   [flags]                         Run persistent JSON-lines worker on stdin/stdout
    doctor   [flags]                         Verify ffmpeg, fpcalc, and store directory access
    update [--check]                         Download and install the latest sonik release (--check only reports it)
    completions <bash|zsh|fish>              Print the shell completion script
    version                                  Print version information as JSON
    help                                     Print this help message

    Run sonik <COMMAND> -h to list the flags of a command. Common flags can also go before the command.

COMMON FLAGS:
    --store <[alias=]path>  Signature store path (repeatable for analyze/list; default: sonik-signatures.json)
    --store-format <fmt>    Store format: auto, json, jsonl, sqlite (default: auto)
    --ffmpeg <path>         Path to ffmpeg binary (default: ffmpeg)
    --fpcalc <path>         Path to fpcalc binary (default: fpcalc)
    --concurrency <n>       Max concurrent media subprocesses (default: CPU count)
    --max-seconds <sec>     Max decoded seconds per input, 0 for unlimited (default: 60)
    --max-bytes <bytes>     Max input size in bytes, 0 for unlimited (default: 26214400)
    --timeout-ms <ms>       Subprocess timeout in ms, 0 for unlimited (default: 15000)
    --min-overlap <frames>  Minimum overlapping Chromaprint frames (default: 8)
    --min-coverage <0..1>   Minimum share of the shorter fingerprint an alignment must cover, 0 disables (default: 0)
    --silence-floor <dB>    Silence floor in dB for jump calculation (default: -50)
    --top-k <n>             Max ranked matches returned (default: 5)
    --id-pattern <pattern>  Custom ID template for register (default: {rand})
    --dup-threshold <0..1>  Duplicate similarity warning threshold, 0 disables (default: 0.85)
    --pretty                Pretty-print CLI JSON output (ignored in worker mode)

EXAMPLES:
    sonik register --label alert-sample --pitch-shifts -2,0,2 ./reference.ogg
    sonik analyze ./input.ogg
    cat ./input.ogg | sonik analyze -
    sonik worker --concurrency 4
    sonik doctor
    sonik update
`, version, runtime.GOOS, runtime.GOARCH)
}

type msDurationValue time.Duration

func (m *msDurationValue) String() string {
	return strconv.Itoa(int(time.Duration(*m) / time.Millisecond))
}

func (m *msDurationValue) Set(val string) error {
	ms, err := strconv.Atoi(val)
	if err != nil {
		return err
	}
	*m = msDurationValue(time.Duration(ms) * time.Millisecond)
	return nil
}

type storeListValue struct {
	specs *[]config.StoreSpec
	seen  bool
}

func (s *storeListValue) String() string {
	if s.specs == nil {
		return ""
	}
	parts := make([]string, len(*s.specs))
	for i, sp := range *s.specs {
		parts[i] = sp.Path
	}
	return strings.Join(parts, string(os.PathListSeparator))
}

func (s *storeListValue) Set(val string) error {
	spec, err := config.ParseStoreSpec(val)
	if err != nil {
		return err
	}
	if !s.seen {
		*s.specs = nil
		s.seen = true
	}
	*s.specs = append(*s.specs, spec)
	return nil
}

func bindCommonFlags(fs *flag.FlagSet, cfg *config.Config) {
	fs.Var(&storeListValue{specs: &cfg.Stores}, "store", "path to signature store (alias=path, repeatable)")
	fs.StringVar(&cfg.StoreFormat, "store-format", cfg.StoreFormat, "store format (auto, json, jsonl, sqlite)")
	fs.StringVar(&cfg.FFmpegPath, "ffmpeg", cfg.FFmpegPath, "path to ffmpeg binary")
	fs.StringVar(&cfg.FpcalcPath, "fpcalc", cfg.FpcalcPath, "path to fpcalc binary")
	fs.IntVar(&cfg.MaxConcurrency, "concurrency", cfg.MaxConcurrency, "maximum concurrent media subprocesses")
	fs.Float64Var(&cfg.MaxAnalyzeSeconds, "max-seconds", cfg.MaxAnalyzeSeconds, "maximum seconds to decode per audio (0 for unlimited)")
	fs.Int64Var(&cfg.MaxInputBytes, "max-bytes", cfg.MaxInputBytes, "maximum input size in bytes (0 for unlimited)")
	fs.IntVar(&cfg.MinOverlapFrames, "min-overlap", cfg.MinOverlapFrames, "minimum overlapping fingerprint frames")
	fs.Float64Var(&cfg.MinCoverage, "min-coverage", cfg.MinCoverage, "minimum share of the shorter fingerprint an alignment must cover (0 disables)")
	fs.Float64Var(&cfg.SilenceFloorDB, "silence-floor", cfg.SilenceFloorDB, "silence floor threshold in dB")
	fs.Var((*msDurationValue)(&cfg.ProcessTimeout), "timeout-ms", "subprocess timeout in milliseconds (0 for unlimited)")
	fs.Var((*msDurationValue)(&cfg.LockTimeout), "lock-timeout-ms", "store file lock timeout in milliseconds (0 to wait indefinitely)")
	fs.Var((*msDurationValue)(&cfg.ShutdownTimeout), "shutdown-timeout-ms", "worker graceful shutdown timeout in milliseconds (0 to wait indefinitely)")
	fs.StringVar(&cfg.IDPattern, "id-pattern", cfg.IDPattern, "custom signature ID template for register")
	fs.Float64Var(&cfg.DupThreshold, "dup-threshold", cfg.DupThreshold, "duplicate similarity warning threshold on register (0 disables)")
	fs.BoolVar(&cfg.Pretty, "pretty", cfg.Pretty, "pretty-print JSON output (ignored in worker mode)")
}

// hoistLeadingFlags moves common flags given before the subcommand to after it,
// so "sonik --pretty list" runs as "sonik list --pretty".
func hoistLeadingFlags(args []string) []string {
	if len(args) == 0 || len(args[0]) < 2 || args[0][0] != '-' {
		return args
	}
	switch args[0] {
	case "-h", "--help", "-v", "--version", "--update":
		return args
	}
	cfg := config.Default()
	fs := flag.NewFlagSet("global", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, &cfg)
	if fs.Parse(args) != nil || fs.NArg() == 0 {
		return args
	}
	rest := fs.Args()
	leading := args[:len(args)-len(rest)]
	out := append([]string{rest[0]}, leading...)
	return append(out, rest[1:]...)
}

// errHelpShown ends a command after -h printed its flags; main exits with status 0.
var errHelpShown = errors.New("help shown")

// errBatchFailed means a batch already reported its failures line by line; main only sets the exit code.
var errBatchFailed = errors.New("batch had failures")

// parseFlags parses args and, for -h or --help, prints the flags of the command to stdout.
// The shell completion scripts read this output to complete flag names.
func parseFlags(fs *flag.FlagSet, args []string) error {
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(os.Stdout)
		fs.PrintDefaults()
		return errHelpShown
	}
	return err
}

// runUpdateCLI parses the update flags first, so that "sonik update -h" prints them
// instead of updating.
func runUpdateCLI(cfg *config.Config, args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&cfg.Pretty, "pretty", cfg.Pretty, "pretty-print JSON output")
	var check bool
	fs.BoolVar(&check, "check", false, "only report whether a newer release exists, without downloading")
	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid update flags", err)
	}
	if fs.NArg() > 0 {
		return serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("unexpected update argument: %s", fs.Arg(0)))
	}
	return runUpdate(cfg.Pretty, check)
}

func runVersion(cfg *config.Config, args []string) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)
	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid version flags", err)
	}
	if err := cfg.Validate(); err != nil {
		return serrors.Wrap(serrors.CodeInvalidConfig, "invalid configuration", err)
	}
	writeJSON(os.Stdout, cliResponse{
		OK:   true,
		Data: versionPayload(),
	}, cfg.Pretty)
	return nil
}

func runDoctor(cfg *config.Config, args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)
	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid doctor flags", err)
	}
	if err := cfg.Validate(); err != nil {
		return serrors.Wrap(serrors.CodeInvalidConfig, "invalid configuration", err)
	}
	return executeDoctorCLI(cfg, os.Stdout)
}

func executeDoctorCLI(cfg *config.Config, out io.Writer) error {
	data, err := inspectDoctor(cfg)
	if err != nil {
		return err
	}
	writeJSON(out, cliResponse{OK: true, Data: data}, cfg.Pretty)
	return nil
}

func inspectDoctor(cfg *config.Config) (map[string]any, error) {
	ffmpegPath, ffmpegErr := exec.LookPath(cfg.FFmpegPath)
	fpcalcPath, fpcalcErr := exec.LookPath(cfg.FpcalcPath)

	storeWritable := true
	storesOK := true
	storePaths := make([]string, len(cfg.Stores))
	storeChecks := make([]map[string]any, 0, len(cfg.Stores))
	for i, sp := range cfg.Stores {
		storePaths[i] = sp.Path
		storeDir := filepath.Dir(sp.Path)
		dirWritable := false
		if info, statErr := os.Stat(storeDir); statErr == nil && info.IsDir() {
			if tmp, err := os.CreateTemp(storeDir, ".sonik-doctor-*"); err == nil {
				tmpPath := tmp.Name()
				closeErr := tmp.Close()
				_ = os.Remove(tmpPath)
				if closeErr == nil {
					dirWritable = true
				}
			}
		}
		if !dirWritable {
			storeWritable = false
		}

		insp := store.InspectReadOnly(sp.Path, store.Format(cfg.StoreFormat))
		if insp.Exists && !insp.Readable {
			storesOK = false
		}
		entry := map[string]any{
			"name":       sp.Name,
			"path":       sp.Path,
			"writable":   dirWritable,
			"format":     string(insp.Format),
			"exists":     insp.Exists,
			"readable":   insp.Readable,
			"signatures": insp.Signatures,
		}
		if insp.SchemaVersion != nil {
			entry["schema_version"] = *insp.SchemaVersion
		}
		if insp.Error != "" {
			entry["error"] = insp.Error
		}
		storeChecks = append(storeChecks, entry)
	}

	primaryStore := ""
	if len(storePaths) > 0 {
		primaryStore = storePaths[0]
	}
	data := map[string]any{
		"version":        version,
		"update_mode":    updateModeName(updateMode),
		"os":             runtime.GOOS,
		"arch":           runtime.GOARCH,
		"ffmpeg_found":   ffmpegErr == nil,
		"ffmpeg_path":    ffmpegPath,
		"fpcalc_found":   fpcalcErr == nil,
		"fpcalc_path":    fpcalcPath,
		"store_path":     primaryStore,
		"store_paths":    storePaths,
		"store_writable": storeWritable,
		"stores":         storeChecks,
	}

	if packageManager != "" {
		data["package_manager"] = packageManager
	}

	msg := fmt.Sprintf("doctor check failed: ffmpeg_found=%v fpcalc_found=%v store_writable=%v stores_ok=%v", ffmpegErr == nil, fpcalcErr == nil, storeWritable, storesOK)
	// Precedence when multiple checks fail:
	// 1. Missing external dependencies (ERR_DEPENDENCY_MISSING)
	// 2. Missing or non-writable store directory (ERR_DEPENDENCY_MISSING, matching v0.1.1)
	// 3. Existing store unreadable, corrupted, or format mismatch (ERR_STORE_IO)
	if ffmpegErr != nil || fpcalcErr != nil {
		return data, serrors.New(serrors.CodeDependencyMissing, msg)
	}
	if !storeWritable {
		return data, serrors.New(serrors.CodeDependencyMissing, msg)
	}
	if !storesOK {
		return data, serrors.New(serrors.CodeStoreIO, msg)
	}

	return data, nil
}

// latestReleaseURL is a variable so tests can point it at a local server.
var latestReleaseURL = fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repoSlug)

func runUpdate(pretty, check bool) error {
	if err := managedUpdateError(updateMode, packageManager, runtime.GOOS); err != nil {
		return err
	}
	resolver := buildUpdateResolver()
	baseClient := newUpdateHTTPClient(resolver)
	rel, client, err := fetchLatestReleaseWithCABackup(baseClient, resolver, latestReleaseURL)
	if err != nil {
		return err
	}

	if check {
		reason := skipUpdateReason(version, rel.TagName)
		data := map[string]any{
			"version":          version,
			"latest_version":   rel.TagName,
			"update_available": reason == "",
		}
		if reason != "" {
			data["reason"] = reason
		}
		writeJSON(os.Stdout, cliResponse{OK: true, Data: data}, pretty)
		return nil
	}

	removeStaleExecutable(runtime.GOOS)
	if reason := skipUpdateReason(version, rel.TagName); reason != "" {
		writeJSON(os.Stdout, cliResponse{
			OK: true,
			Data: map[string]any{
				"updated":        false,
				"version":        version,
				"latest_version": rel.TagName,
				"reason":         reason,
			},
		}, pretty)
		return nil
	}

	assetName := fmt.Sprintf("sonik-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		assetName += ".exe"
	}

	baseDownload := fmt.Sprintf("https://github.com/%s/releases/download/%s", repoSlug, rel.TagName)
	checksumBytes, err := downloadBytes(client, baseDownload+"/checksums.sha256", maxChecksumsBytes)
	if err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "failed to download checksums.sha256", err)
	}

	expectedHash := parseChecksumForAsset(string(checksumBytes), assetName)
	if expectedHash == "" {
		return serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("checksum not found for %s", assetName))
	}

	binaryBytes, err := downloadBytes(client, baseDownload+"/"+assetName, maxBinaryBytes)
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

	if err := replaceExecutable(tmpPath, exePath, runtime.GOOS); err != nil {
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
	}, pretty)
	return nil
}

// replaceExecutable moves the downloaded binary over exePath. Windows does not allow
// overwriting a running .exe, but does allow renaming it, so the current one is moved
// to exePath+".old" first and put back if the new one cannot take its place.
func replaceExecutable(tmpPath, exePath, goos string) error {
	if goos != "windows" {
		return os.Rename(tmpPath, exePath)
	}
	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)
	if err := os.Rename(exePath, oldPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, exePath); err != nil {
		if restoreErr := os.Rename(oldPath, exePath); restoreErr != nil {
			return fmt.Errorf("%w (restoring the previous executable from %s also failed: %v)", err, oldPath, restoreErr)
		}
		return err
	}
	return nil
}

// removeStaleExecutable deletes the .old binary a previous Windows update left behind;
// it could not be deleted then because it was still running.
func removeStaleExecutable(goos string) {
	if goos != "windows" {
		return
	}
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}
	_ = os.Remove(exePath + ".old")
}

// skipUpdateReason returns why the installed version must not be replaced by latest,
// or "" when latest is newer. Local builds ("dev") are never replaced.
func skipUpdateReason(installed, latest string) string {
	cmp, ok := compareVersions(latest, installed)
	switch {
	case !ok:
		if _, installedOK := compareVersions(installed, installed); !installedOK {
			return "dev_build"
		}
		return "unrecognized_latest"
	case cmp == 0:
		return "up_to_date"
	case cmp < 0:
		return "newer_than_latest"
	}
	return ""
}

// compareVersions compares two vMAJOR.MINOR.PATCH[-pre] tags. ok is false when either
// does not parse. A pre-release is lower than the release of the same core.
// shortcut: pre-release suffixes compare as whole strings (rc.10 < rc.9); switch to
// golang.org/x/mod/semver if tags ever need numeric pre-release parts.
func compareVersions(a, b string) (cmp int, ok bool) {
	parse := func(v string) (core [3]int, pre string, ok bool) {
		v, found := strings.CutPrefix(v, "v")
		if !found {
			return core, "", false
		}
		v, pre, _ = strings.Cut(v, "-")
		parts := strings.Split(v, ".")
		if len(parts) != 3 {
			return core, "", false
		}
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil || n < 0 {
				return core, "", false
			}
			core[i] = n
		}
		return core, pre, true
	}
	ac, ap, aok := parse(a)
	bc, bp, bok := parse(b)
	if !aok || !bok {
		return 0, false
	}
	for i := range ac {
		if ac[i] != bc[i] {
			if ac[i] < bc[i] {
				return -1, true
			}
			return 1, true
		}
	}
	switch {
	case ap == bp:
		return 0, true
	case ap == "":
		return 1, true
	case bp == "":
		return -1, true
	}
	return strings.Compare(ap, bp), true
}

func fetchLatestRelease(client *http.Client, apiURL string) (githubRelease, error) {
	req, err := http.NewRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return githubRelease{}, serrors.Wrap(serrors.CodeInvalidRequest, "failed to create release check request", err)
	}
	req.Header.Set("User-Agent", "sonik-updater")

	resp, err := client.Do(req)
	if err != nil {
		return githubRelease{}, serrors.Wrap(serrors.CodeInvalidRequest, "failed to query latest release", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return githubRelease{}, serrors.New(serrors.CodeInvalidRequest, releaseStatusMessage(resp))
	}

	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return githubRelease{}, serrors.Wrap(serrors.CodeInvalidRequest, "failed to decode release metadata", err)
	}
	return rel, nil
}

// releaseStatusMessage names the reset time when the unauthenticated API limit (60 requests per hour) is spent.
func releaseStatusMessage(resp *http.Response) string {
	limited := resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests
	reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64)
	if !limited || resp.Header.Get("X-RateLimit-Remaining") != "0" || err != nil {
		return fmt.Sprintf("release API returned status %d", resp.StatusCode)
	}
	// The zone is printed because builds without zone data (linux build on Termux) fall back to UTC.
	return fmt.Sprintf("GitHub API rate limit exceeded; try again after %s", time.Unix(reset, 0).Local().Format("15:04 MST"))
}

// Download caps: the body is held in memory before the SHA-256 check, so an oversized
// response must fail before it can exhaust memory. Release binaries are ~10 MiB.
const (
	maxChecksumsBytes = 64 << 10
	maxBinaryBytes    = 128 << 20
)

func downloadBytes(client *http.Client, url string, maxBytes int64) ([]byte, error) {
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
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("download exceeds %d bytes", maxBytes)
	}
	return data, nil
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

func readStdinLimited(r io.Reader, maxBytes int64) ([]byte, error) {
	var data []byte
	var err error
	if maxBytes > 0 {
		data, err = io.ReadAll(io.LimitReader(r, maxBytes+1))
	} else {
		data, err = io.ReadAll(r)
	}
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeInvalidInput, "failed to read audio from stdin", err)
	}
	if len(data) == 0 {
		return nil, serrors.New(serrors.CodeInvalidInput, "input audio is empty")
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, serrors.New(
			serrors.CodeInvalidInput,
			fmt.Sprintf("input audio exceeds max_input_bytes (%d > %d)", len(data), maxBytes),
		)
	}
	return data, nil
}

func runAnalyze(cfg *config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)
	topK := cfg.TopK
	fs.IntVar(&topK, "top-k", topK, "maximum ranked matches to return")
	var recursive bool
	fs.BoolVar(&recursive, "recursive", false, "recursively scan subdirectories (batch mode)")

	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid analyze flags", err)
	}

	analyzer, err := engine.New(*cfg, logger)
	if err != nil {
		return err
	}

	targets := fs.Args()
	if len(targets) == 0 {
		return serrors.New(serrors.CodeInvalidInput, "missing audio file path or '-' for stdin")
	}
	target := targets[0]
	if len(targets) > 1 || isDir(target) {
		files, expandErr := expandAnalyzeTargets(targets, recursive)
		if expandErr != nil {
			return expandErr
		}
		if !analyzeBatch(context.Background(), analyzer, files, topK, cfg.MaxConcurrency, os.Stdout) {
			return errBatchFailed
		}
		return nil
	}

	ctx := context.Background()
	var result engine.AnalysisResult
	if target == "-" {
		raw, readErr := readStdinLimited(os.Stdin, cfg.MaxInputBytes)
		if readErr != nil {
			return readErr
		}
		result, err = analyzer.AnalyzeBytes(ctx, raw, topK)
	} else {
		result, err = analyzer.AnalyzeFile(ctx, target, topK)
	}
	if err != nil {
		return err
	}

	writeJSON(os.Stdout, cliResponse{OK: true, Data: result}, cfg.Pretty)
	return nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// expandAnalyzeTargets turns batch targets into files: directories are expanded, other paths pass through
// so a missing file becomes its own error line instead of aborting the batch.
func expandAnalyzeTargets(targets []string, recursive bool) ([]string, error) {
	var files []string
	for _, t := range targets {
		if t == "-" {
			return nil, serrors.New(serrors.CodeInvalidRequest, "'-' (stdin) cannot be combined with other targets")
		}
		if !isDir(t) {
			files = append(files, t)
			continue
		}
		found, err := audiofiles.ExpandDir(t, recursive)
		if err != nil {
			return nil, err
		}
		files = append(files, found...)
	}
	if len(files) == 0 {
		return nil, serrors.New(serrors.CodeInvalidInput, "no supported audio files found")
	}
	return files, nil
}

type batchLine struct {
	OK    bool                   `json:"ok"`
	File  string                 `json:"file"`
	Data  *engine.AnalysisResult `json:"data,omitempty"`
	Error *cliErrorEntry         `json:"error,omitempty"`
}

// analyzeBatch writes one JSON line per file, in input order, and reports whether every file succeeded.
func analyzeBatch(ctx context.Context, analyzer *engine.Analyzer, files []string, topK, workers int, w io.Writer) bool {
	type item struct {
		res  engine.AnalysisResult
		err  error
		done chan struct{}
	}
	items := make([]item, len(files))
	jobs := make(chan int, len(files))
	for i := range files {
		items[i].done = make(chan struct{})
		jobs <- i
	}
	close(jobs)

	workers = max(1, min(workers, len(files)))
	for range workers {
		go func() {
			for i := range jobs {
				items[i].res, items[i].err = analyzer.AnalyzeFile(ctx, files[i], topK)
				close(items[i].done)
			}
		}()
	}

	allOK := true
	for i := range items {
		<-items[i].done
		line := batchLine{OK: items[i].err == nil, File: files[i]}
		if items[i].err != nil {
			allOK = false
			line.Error = &cliErrorEntry{Code: serrors.ExtractCode(items[i].err), Message: items[i].err.Error()}
		} else {
			line.Data = &items[i].res
		}
		writeJSON(w, line, false)
	}
	return allOK
}

func runRegister(cfg *config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("register", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)

	var label string
	var pitchList string
	fs.StringVar(&label, "label", "", "signature label")
	fs.StringVar(&pitchList, "pitch-shifts", "0", "comma-separated pitch shifts in semitones")

	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid register flags", err)
	}

	analyzer, err := engine.New(*cfg, logger)
	if err != nil {
		return err
	}

	return executeRegisterCLI(context.Background(), *cfg, analyzer, os.Stdin, os.Stdout, label, pitchList, fs.Arg(0))
}

func executeRegisterCLI(
	ctx context.Context,
	cfg config.Config,
	analyzer *engine.Analyzer,
	in io.Reader,
	out io.Writer,
	label string,
	pitchList string,
	target string,
) error {
	if target == "" {
		return serrors.New(serrors.CodeInvalidInput, "missing audio file path or '-' for stdin")
	}

	shifts, err := parsePitchShifts(pitchList)
	if err != nil {
		return serrors.Wrap(serrors.CodeInvalidInput, "invalid pitch-shifts list", err)
	}

	var src engine.AudioSource
	if target == "-" {
		raw, readErr := readStdinLimited(in, cfg.MaxInputBytes)
		if readErr != nil {
			return readErr
		}
		src = engine.AudioSource{
			Data:       raw,
			SourceName: "stdin",
		}
	} else {
		src = engine.AudioSource{
			FilePath:   target,
			SourceName: engine.SourceNameFromPath(target),
		}
	}

	created, warnings, err := analyzer.RegisterWithWarnings(ctx, src, label, engine.RegisterOptions{
		PitchShiftsSemitones: shifts,
	})
	if err != nil {
		return err
	}

	writeJSON(out, cliResponse{OK: true, Data: created, Warnings: warnings}, cfg.Pretty)
	return nil
}

func runList(cfg *config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)

	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid list flags", err)
	}

	analyzer, err := engine.New(*cfg, logger)
	if err != nil {
		return err
	}
	defer analyzer.Close()

	items, err := analyzer.ListEntries(nil)
	if err != nil {
		return err
	}

	writeJSON(os.Stdout, cliResponse{OK: true, Data: items}, cfg.Pretty)
	return nil
}

func runRemove(cfg *config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)

	var id string
	var label string
	fs.StringVar(&id, "id", "", "signature ID to remove")
	fs.StringVar(&label, "label", "", "signature label to remove all matching signatures")

	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid remove flags", err)
	}
	if (id == "") == (label == "") {
		return serrors.New(serrors.CodeInvalidConfig, "remove requires exactly one of --id or --label")
	}

	analyzer, err := engine.New(*cfg, logger)
	if err != nil {
		return err
	}

	return executeRemoveCLI(cfg.Pretty, analyzer, os.Stdout, id, label)
}

func executeRemoveCLI(pretty bool, analyzer *engine.Analyzer, out io.Writer, id, label string) error {
	if (id == "") == (label == "") {
		return serrors.New(serrors.CodeInvalidConfig, "remove requires exactly one of --id or --label")
	}

	if id != "" {
		if err := analyzer.RemoveSignature(id); err != nil {
			return err
		}
		writeJSON(out, cliResponse{OK: true, Data: map[string]string{"removed_id": id}}, pretty)
		return nil
	}

	removed, err := analyzer.RemoveByLabel(label)
	if err != nil {
		return err
	}
	writeJSON(out, cliResponse{OK: true, Data: map[string]any{"removed": removed}}, pretty)
	return nil
}

func runExport(cfg *config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)

	var outPath string
	var outFormat string
	var overwrite bool
	fs.StringVar(&outPath, "out", "", "output file path")
	fs.StringVar(&outFormat, "out-format", "auto", "output format (auto, json, jsonl, sqlite)")
	fs.BoolVar(&overwrite, "overwrite", false, "overwrite existing output file")

	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid export flags", err)
	}
	if _, err := store.ParseFormat(outFormat); err != nil {
		return err
	}

	analyzer, err := engine.New(*cfg, logger)
	if err != nil {
		return err
	}
	defer analyzer.Close()

	return executeExportCLI(cfg.Pretty, analyzer, os.Stdout, outPath, store.Format(outFormat), overwrite)
}

func executeExportCLI(pretty bool, analyzer *engine.Analyzer, out io.Writer, outPath string, outFormat store.Format, overwrite bool) error {
	count, err := analyzer.Export(outPath, outFormat, overwrite)
	if err != nil {
		return err
	}
	writeJSON(out, cliResponse{
		OK: true,
		Data: map[string]any{
			"exported": count,
			"out":      outPath,
		},
	}, pretty)
	return nil
}

func runImport(cfg *config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)

	var inPath string
	var inFormat string
	var onConflict string
	fs.StringVar(&inPath, "in", "", "input file path")
	fs.StringVar(&inFormat, "in-format", "auto", "input format (auto, json, jsonl, sqlite)")
	fs.StringVar(&onConflict, "on-conflict", "fail", "conflict handling (fail or skip)")

	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid import flags", err)
	}
	if _, err := store.ParseFormat(inFormat); err != nil {
		return err
	}

	analyzer, err := engine.New(*cfg, logger)
	if err != nil {
		return err
	}
	defer analyzer.Close()

	return executeImportCLI(cfg.Pretty, analyzer, os.Stdout, inPath, store.Format(inFormat), onConflict)
}

func executeImportCLI(pretty bool, analyzer *engine.Analyzer, out io.Writer, inPath string, inFormat store.Format, onConflict string) error {
	imported, skipped, err := analyzer.Import(inPath, inFormat, onConflict)
	if err != nil {
		return err
	}
	writeJSON(out, cliResponse{
		OK: true,
		Data: map[string]any{
			"imported": imported,
			"skipped":  skipped,
		},
	}, pretty)
	return nil
}

func runCompare(cfg *config.Config, args []string) error {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)

	var pathA string
	var pathB string
	threshold := 0.85
	fs.StringVar(&pathA, "a", "", "source store A path")
	fs.StringVar(&pathB, "b", "", "target store B path")
	fs.Float64Var(&threshold, "threshold", threshold, "minimum similarity threshold in [0.0, 1.0]")

	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid compare flags", err)
	}
	if err := cfg.Validate(); err != nil {
		return serrors.Wrap(serrors.CodeInvalidConfig, "invalid configuration", err)
	}

	return executeCompareCLI(cfg.Pretty, os.Stdout, engine.CompareOptions{
		PathA:            pathA,
		PathB:            pathB,
		Threshold:        threshold,
		MinOverlapFrames: cfg.MinOverlapFrames,
		MinCoverage:      cfg.MinCoverage,
		Concurrency:      cfg.MaxConcurrency,
	})
}

func executeCompareCLI(pretty bool, out io.Writer, opts engine.CompareOptions) error {
	res, err := engine.CompareStores(opts)
	if err != nil {
		return err
	}
	writeJSON(out, cliResponse{OK: true, Data: res}, pretty)
	return nil
}

func runCalibrate(cfg *config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("calibrate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)

	var posDir string
	var negDir string
	var recursive bool
	fs.StringVar(&posDir, "positives", "", "directory containing positive audio samples")
	fs.StringVar(&negDir, "negatives", "", "directory containing negative audio samples")
	fs.BoolVar(&recursive, "recursive", false, "recursively scan subdirectories")

	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid calibrate flags", err)
	}
	if err := cfg.Validate(); err != nil {
		return serrors.Wrap(serrors.CodeInvalidConfig, "invalid configuration", err)
	}

	res, err := engine.Calibrate(context.Background(), engine.CalibrateOptions{
		Config:       *cfg,
		Logger:       logger,
		PositivesDir: posDir,
		NegativesDir: negDir,
		Recursive:    recursive,
	})
	if err != nil {
		return err
	}
	writeJSON(os.Stdout, cliResponse{OK: true, Data: res}, cfg.Pretty)
	return nil
}

func runWorker(cfg *config.Config, logger *slog.Logger, args []string) error {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, cfg)

	if err := parseFlags(fs, args); err != nil {
		return serrors.Wrap(serrors.CodeInvalidRequest, "invalid worker flags", err)
	}

	analyzer, err := engine.New(*cfg, logger)
	if err != nil {
		return err
	}

	stopReading, cancelRead := context.WithCancel(context.Background())
	defer cancelRead()
	hardCtx, hardCancel := context.WithCancel(context.Background())
	defer hardCancel()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	go func() {
		select {
		case <-sigCh:
			cancelRead()
		case <-hardCtx.Done():
			return
		}
		select {
		case <-sigCh:
			hardCancel()
		case <-hardCtx.Done():
			return
		}
	}()

	exitCode, err := runWorkerLoop(stopReading, hardCtx, hardCancel, os.Stdin, os.Stdout, analyzer, workerLoopOptions{
		maxConcurrency:  cfg.MaxConcurrency,
		maxInputBytes:   cfg.MaxInputBytes,
		shutdownTimeout: cfg.ShutdownTimeout,
	})
	if err != nil {
		return err
	}
	if exitCode != 0 {
		os.Exit(exitCode)
	}
	return nil
}

type workerLoopOptions struct {
	maxConcurrency  int
	maxInputBytes   int64
	shutdownTimeout time.Duration
	onLineRead      func(id string)
}

type readLineResult struct {
	line    string
	tooLong bool
	err     error
}

func readLineWithLimit(r *bufio.Reader, maxLineBytes int64) (string, bool, error) {
	var buf []byte
	exceeded := false

	for {
		frag, err := r.ReadSlice('\n')
		if !exceeded {
			if maxLineBytes > 0 && int64(len(buf))+int64(len(frag)) > maxLineBytes {
				exceeded = true
				buf = nil
			} else {
				buf = append(buf, frag...)
			}
		}

		if err == nil {
			break
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			if len(buf) == 0 && !exceeded {
				return "", false, io.EOF
			}
			break
		}
		return "", false, err
	}

	if exceeded {
		return "", true, nil
	}
	return strings.TrimSpace(string(buf)), false, nil
}

func runWorkerLoop(
	stopReading context.Context,
	hardCtx context.Context,
	hardCancel context.CancelFunc,
	in io.Reader,
	out io.Writer,
	analyzer *engine.Analyzer,
	opts workerLoopOptions,
) (int, error) {
	maxConcurrency := opts.maxConcurrency
	if maxConcurrency < 1 {
		maxConcurrency = 1
	}

	var maxLineBytes int64
	if opts.maxInputBytes > 0 {
		maxLineBytes = (opts.maxInputBytes*4)/3 + 4096
	}

	if hardCtx == nil {
		var cancel context.CancelFunc
		hardCtx, cancel = context.WithCancel(context.Background())
		hardCancel = cancel
		defer cancel()
	}

	bufOut := bufio.NewWriter(out)
	var outMu sync.Mutex
	writeResp := func(v any) {
		outMu.Lock()
		writeJSON(bufOut, v, false)
		_ = bufOut.Flush()
		outMu.Unlock()
	}

	sem := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup
	var hadShutdownFailure atomic.Bool

	linesCh := make(chan readLineResult)
	go func() {
		defer close(linesCh)
		reader := bufio.NewReaderSize(in, 64*1024)
		for {
			line, tooLong, err := readLineWithLimit(reader, maxLineBytes)
			if err == io.EOF {
				return
			}
			select {
			case linesCh <- readLineResult{line: line, tooLong: tooLong, err: err}:
			case <-stopReading.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	var readErr error
	signaled := false

readLoop:
	for {
		select {
		case <-stopReading.Done():
			signaled = true
			break readLoop
		case res, ok := <-linesCh:
			if !ok {
				break readLoop
			}
			if res.err != nil {
				readErr = serrors.Wrap(serrors.CodeInvalidRequest, "worker stdin read failed", res.err)
				break readLoop
			}
			if res.tooLong {
				writeResp(workerResponse{
					OK: false,
					Error: &cliErrorEntry{
						Code:    serrors.CodeInvalidInput,
						Message: serrors.New(serrors.CodeInvalidInput, "worker request line exceeds maximum length").Error(),
					},
				})
				continue
			}
			if res.line == "" {
				continue
			}

			var req workerRequest
			if unmarshalErr := json.Unmarshal([]byte(res.line), &req); unmarshalErr != nil {
				writeResp(workerResponse{
					OK: false,
					Error: &cliErrorEntry{
						Code:    serrors.CodeInvalidRequest,
						Message: "invalid JSON request",
					},
				})
				continue
			}

			if opts.onLineRead != nil {
				opts.onLineRead(req.ID)
			}

			wg.Add(1)
			go func(r workerRequest) {
				defer wg.Done()

				sendShuttingDown := func() {
					hadShutdownFailure.Store(true)
					err := serrors.New(serrors.CodeShuttingDown, "worker is shutting down")
					writeResp(workerResponse{
						ID: r.ID,
						OK: false,
						Error: &cliErrorEntry{
							Code:    serrors.CodeShuttingDown,
							Message: err.Error(),
						},
					})
				}

				if stopReading.Err() != nil {
					sendShuttingDown()
					return
				}

				select {
				case sem <- struct{}{}:
				case <-stopReading.Done():
					sendShuttingDown()
					return
				}
				defer func() { <-sem }()

				resp := handleWorkerRequest(hardCtx, analyzer, r, opts.maxInputBytes)
				if !resp.OK && resp.Error != nil && resp.Error.Code == serrors.CodeShuttingDown {
					hadShutdownFailure.Store(true)
				}
				writeResp(resp)
			}(req)
		}
	}

	if stopReading.Err() != nil {
		signaled = true
	}

	if signaled {
		doneCh := make(chan struct{})
		go func() {
			wg.Wait()
			close(doneCh)
		}()

		if opts.shutdownTimeout > 0 {
			timer := time.NewTimer(opts.shutdownTimeout)
			select {
			case <-doneCh:
				timer.Stop()
			case <-timer.C:
				if hardCancel != nil {
					hardCancel()
				}
				<-doneCh
			case <-hardCtx.Done():
				timer.Stop()
				<-doneCh
			}
		} else {
			select {
			case <-doneCh:
			case <-hardCtx.Done():
				<-doneCh
			}
		}
	} else {
		wg.Wait()
	}

	outMu.Lock()
	_ = bufOut.Flush()
	outMu.Unlock()

	if readErr != nil {
		return 1, readErr
	}
	if signaled && hadShutdownFailure.Load() {
		return 1, nil
	}
	return 0, nil
}

func decodeAudioBase64(encoded string, maxBytes int64) ([]byte, error) {
	if maxBytes > 0 && int64(base64.StdEncoding.DecodedLen(len(encoded))) > maxBytes {
		return nil, serrors.New(
			serrors.CodeInvalidInput,
			fmt.Sprintf("decoded audio_base64 exceeds max_input_bytes (> %d)", maxBytes),
		)
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeInvalidInput, "invalid audio_base64 payload", err)
	}
	if len(raw) == 0 {
		return nil, serrors.New(serrors.CodeInvalidInput, "input audio is empty")
	}
	if maxBytes > 0 && int64(len(raw)) > maxBytes {
		return nil, serrors.New(
			serrors.CodeInvalidInput,
			fmt.Sprintf("input audio exceeds max_input_bytes (%d > %d)", len(raw), maxBytes),
		)
	}
	return raw, nil
}

func handleWorkerRequest(ctx context.Context, analyzer *engine.Analyzer, req workerRequest, maxInputBytes int64) workerResponse {
	var data any
	var warnings []engine.Warning
	var err error

	switch req.Op {
	case "analyze":
		if req.AudioBase64 != "" {
			var raw []byte
			raw, err = decodeAudioBase64(req.AudioBase64, maxInputBytes)
			if err == nil {
				data, err = analyzer.AnalyzeBytesStores(ctx, raw, req.TopK, req.Stores)
			}
		} else if req.FilePath != "" {
			data, err = analyzer.AnalyzeFileStores(ctx, req.FilePath, req.TopK, req.Stores)
		} else {
			err = serrors.New(serrors.CodeInvalidInput, "analyze requires file_path or audio_base64")
		}
	case "register":
		hasFile := req.FilePath != ""
		hasB64 := req.AudioBase64 != ""
		if hasFile == hasB64 {
			err = serrors.New(serrors.CodeInvalidRequest, "register requires exactly one of file_path or audio_base64")
		} else if hasB64 {
			var raw []byte
			raw, err = decodeAudioBase64(req.AudioBase64, maxInputBytes)
			if err == nil {
				data, warnings, err = analyzer.RegisterForStore(ctx, req.Store, engine.AudioSource{
					Data:       raw,
					SourceName: "buffer",
				}, req.Label, engine.RegisterOptions{
					PitchShiftsSemitones: req.PitchShifts,
					IDPattern:            req.IDPattern,
				})
			}
		} else {
			data, warnings, err = analyzer.RegisterFileForStore(ctx, req.Store, req.FilePath, req.Label, engine.RegisterOptions{
				PitchShiftsSemitones: req.PitchShifts,
				IDPattern:            req.IDPattern,
			})
		}
	case "list":
		data, err = analyzer.ListEntries(req.Stores)
	case "remove":
		hasID := req.SignatureID != ""
		hasLabel := req.Label != ""
		if hasID == hasLabel {
			err = serrors.New(serrors.CodeInvalidRequest, "remove requires exactly one of signature_id or label")
		} else if hasID {
			err = analyzer.RemoveSignatureFromStore(req.Store, req.SignatureID)
			if err == nil {
				data = map[string]string{"removed_id": req.SignatureID}
			}
		} else {
			var removed []string
			removed, err = analyzer.RemoveByLabelFromStore(req.Store, req.Label)
			if err == nil {
				data = map[string]any{"removed": removed}
			}
		}
	case "version":
		data = versionPayload()
	case "ping":
		data = map[string]bool{"pong": true}
	default:
		err = serrors.New(serrors.CodeInvalidRequest, fmt.Sprintf("unknown worker op: %s", req.Op))
	}

	if err != nil {
		code := serrors.ExtractCode(err)
		msg := err.Error()
		if ctx.Err() != nil {
			code = serrors.CodeShuttingDown
			msg = serrors.New(serrors.CodeShuttingDown, "worker is shutting down").Error()
		}
		return workerResponse{
			ID: req.ID,
			OK: false,
			Error: &cliErrorEntry{
				Code:    code,
				Message: msg,
			},
		}
	}

	return workerResponse{
		ID:       req.ID,
		OK:       true,
		Data:     data,
		Warnings: warnings,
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

func versionPayload() map[string]string {
	p := map[string]string{
		"version":     version,
		"commit":      commit,
		"built_at":    builtAt,
		"go_version":  runtime.Version(),
		"os":          runtime.GOOS,
		"arch":        runtime.GOARCH,
		"update_mode": updateModeName(updateMode),
	}
	if packageManager != "" {
		p["package_manager"] = packageManager
	}
	return p
}

func writeJSON(w io.Writer, v any, pretty bool) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if pretty {
		enc.SetIndent("", "  ")
	}
	_ = enc.Encode(v)
}
