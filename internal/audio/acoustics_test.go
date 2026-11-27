package audio

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestComputeAcousticsFromPCM16_Empty(t *testing.T) {
	signals := ComputeAcousticsFromPCM16(nil, -50)
	if signals.TotalWindows != 0 || signals.OverallRMSDB != nil {
		t.Fatalf("expected empty signals, got %+v", signals)
	}
}

func TestComputeAcousticsFromPCM16_SilenceFloorFiltersInitialSilence(t *testing.T) {
	samples := SamplesPerWindow * 3
	buf := make([]byte, samples*2)
	amp := int16(math.Round(0.5 * 32767))

	for i := SamplesPerWindow; i < samples; i++ {
		val := amp
		if i%2 == 0 {
			val = -amp
		}
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], uint16(val))
	}

	signals := ComputeAcousticsFromPCM16(buf, -50)
	if signals.TotalWindows != 3 {
		t.Fatalf("expected 3 total windows, got %d", signals.TotalWindows)
	}
	if signals.AudibleWindows != 2 {
		t.Fatalf("expected 2 audible windows after silence floor, got %d", signals.AudibleWindows)
	}
	if signals.AudibleMaxJumpDB > 1.0 {
		t.Fatalf("expected minimal jump among audible windows, got %f", signals.AudibleMaxJumpDB)
	}
}
