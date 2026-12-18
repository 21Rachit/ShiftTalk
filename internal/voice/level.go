package voice

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

// ErrMicBlocked means the recording is digital silence: macOS gave the
// program no microphone (permission missing or not allowed for the app).
var ErrMicBlocked = errors.New("the recording is pure silence: macOS is blocking the microphone")

// minPeak is the quietest loudest-sample a recording needs to be worth
// transcribing: -45 dBFS. Room noise measured on this Mac peaked near -50.
const minPeak = 184

// checkLevel says whether a 16-bit WAV recording has enough sound to
// transcribe: ErrMicBlocked for digital silence, ErrNothingHeard for
// near-silence, nil otherwise.
func checkLevel(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	data, err := wavData(b)
	if err != nil {
		return err
	}
	peak := 0
	for i := 0; i+1 < len(data); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(data[i:])))
		if v < 0 {
			v = -v
		}
		peak = max(peak, v)
	}
	switch {
	case peak <= 1:
		return ErrMicBlocked
	case peak < minPeak:
		return ErrNothingHeard
	}
	return nil
}

// wavData returns the samples of a RIFF/WAVE file, skipping any extra chunks
// (ffmpeg may add a LIST chunk before the data).
func wavData(b []byte) ([]byte, error) {
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, fmt.Errorf("not a WAV file")
	}
	for i := 12; i+8 <= len(b); {
		id, size := string(b[i:i+4]), int(binary.LittleEndian.Uint32(b[i+4:]))
		i += 8
		if id == "data" {
			return b[i:min(i+size, len(b))], nil
		}
		i += size + size%2
	}
	return nil, fmt.Errorf("WAV file has no data")
}
