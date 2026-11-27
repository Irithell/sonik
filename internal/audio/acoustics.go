// Package audio decodes media streams into 16 kHz mono PCM, extracts Chromaprint
// fingerprints, and computes signal metrics.
package audio

import (
	"encoding/binary"
	"math"
)

const (
	SampleRateHZ      = 16000
	SamplesPerWindow  = 4000
	int16MaxAmplitude = 32768.0
	minAmplitude      = 1e-10
)

// AcousticSignals holds energy, dynamic range, and zero-crossing metrics from PCM samples.
type AcousticSignals struct {
	OverallPeakDB    *float64 `json:"overall_peak_db"`
	OverallRMSDB     *float64 `json:"overall_rms_db"`
	CrestFactor      *float64 `json:"crest_factor"`
	AudibleMaxJumpDB float64  `json:"audible_max_jump_db"`
	AudibleWindows   int      `json:"audible_windows"`
	TotalWindows     int      `json:"total_windows"`
	ClippedRatio     float64  `json:"clipped_ratio"`
	ZeroCrossingRate float64  `json:"zero_crossing_rate"`
}

// ComputeAcousticsFromPCM16 returns an [AcousticSignals] summary from 16-bit signed
// little-endian PCM samples, ignoring windows below silenceFloorDB when computing jumps.
func ComputeAcousticsFromPCM16(pcm []byte, silenceFloorDB float64) AcousticSignals {
	sampleCount := len(pcm) / 2
	if sampleCount == 0 {
		return AcousticSignals{}
	}

	var globalSumSq float64
	var globalPeak float64
	var zeroCrossings int
	var prevSign int

	windowRMSDB := make([]float64, 0, (sampleCount/SamplesPerWindow)+1)
	var windowSumSq float64
	var windowSamples int

	for i := 0; i < sampleCount; i++ {
		raw := int16(binary.LittleEndian.Uint16(pcm[i*2 : i*2+2]))
		sample := float64(raw) / int16MaxAmplitude
		absSample := math.Abs(sample)

		if absSample > globalPeak {
			globalPeak = absSample
		}

		sq := sample * sample
		globalSumSq += sq
		windowSumSq += sq
		windowSamples++

		sign := 0
		if sample > 0 {
			sign = 1
		} else if sample < 0 {
			sign = -1
		}

		if sign != 0 {
			if prevSign != 0 && sign != prevSign {
				zeroCrossings++
			}
			prevSign = sign
		}

		if windowSamples == SamplesPerWindow {
			rms := math.Sqrt(windowSumSq / float64(windowSamples))
			db := 20 * math.Log10(math.Max(rms, minAmplitude))
			windowRMSDB = append(windowRMSDB, db)
			windowSumSq = 0
			windowSamples = 0
		}
	}

	if windowSamples > 0 {
		rms := math.Sqrt(windowSumSq / float64(windowSamples))
		db := 20 * math.Log10(math.Max(rms, minAmplitude))
		windowRMSDB = append(windowRMSDB, db)
	}

	globalRMS := math.Sqrt(globalSumSq / float64(sampleCount))
	rmsDB := roundTo(20*math.Log10(math.Max(globalRMS, minAmplitude)), 2)
	peakDB := roundTo(20*math.Log10(math.Max(globalPeak, minAmplitude)), 2)

	var crestPtr *float64
	if globalRMS > minAmplitude {
		crest := roundTo(globalPeak/globalRMS, 2)
		crestPtr = &crest
	}

	audibleWindows := make([]float64, 0, len(windowRMSDB))
	clippedCount := 0
	for _, db := range windowRMSDB {
		if db >= silenceFloorDB {
			audibleWindows = append(audibleWindows, db)
			if db >= -3.0 {
				clippedCount++
			}
		}
	}

	maxJump := 0.0
	for i := 1; i < len(audibleWindows); i++ {
		jump := audibleWindows[i] - audibleWindows[i-1]
		if jump > maxJump {
			maxJump = jump
		}
	}

	clippedRatio := 0.0
	if len(audibleWindows) > 0 {
		clippedRatio = roundTo(float64(clippedCount)/float64(len(audibleWindows)), 3)
	}

	return AcousticSignals{
		OverallPeakDB:    &peakDB,
		OverallRMSDB:     &rmsDB,
		CrestFactor:      crestPtr,
		AudibleMaxJumpDB: roundTo(maxJump, 2),
		AudibleWindows:   len(audibleWindows),
		TotalWindows:     len(windowRMSDB),
		ClippedRatio:     clippedRatio,
		ZeroCrossingRate: roundTo(float64(zeroCrossings)/float64(sampleCount), 4),
	}
}

func roundTo(val float64, decimals int) float64 {
	factor := math.Pow10(decimals)
	return math.Round(val*factor) / factor
}
