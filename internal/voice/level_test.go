package voice

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// writeWAV writes a 16 kHz mono 16-bit WAV of a tone at the given peak
// amplitude (0 = digital silence) lasting secs.
func writeWAV(t *testing.T, peak int16, secs float64) string {
	t.Helper()
	n := int(16000 * secs)
	data := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		v := int16(float64(peak) * math.Sin(2*math.Pi*440*float64(i)/16000))
		binary.LittleEndian.PutUint16(data[2*i:], uint16(v))
	}
	h := make([]byte, 44)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+len(data)))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], 16000)
	binary.LittleEndian.PutUint32(h[28:], 32000)
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(len(data)))
	path := filepath.Join(t.TempDir(), "x.wav")
	if err := os.WriteFile(path, append(h, data...), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A recording with no real sound is never transcribed: Whisper invents words
// ("you", "Thank you.") from silence. Digital silence means macOS blocked the
// microphone, and the message says so.
func TestSilentRecordingsAreRejected(t *testing.T) {
	cases := []struct {
		name string
		peak int16
		want error
	}{
		{"blocked microphone (all zeros)", 0, ErrMicBlocked},
		{"room noise only (about -60 dB)", 33, ErrNothingHeard},
		{"speech (about -12 dB)", 8000, nil},
		{"quiet speech (about -40 dB)", 330, nil},
	}
	for _, c := range cases {
		if got := checkLevel(writeWAV(t, c.peak, 2)); got != c.want {
			t.Errorf("%s: checkLevel = %v, want %v", c.name, got, c.want)
		}
	}
	if got := checkLevel(filepath.Join(t.TempDir(), "missing.wav")); got == nil {
		t.Error("a missing file passed")
	}
}
