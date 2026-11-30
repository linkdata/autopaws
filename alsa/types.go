// Package alsa defines PCM types and Linux ALSA capture.
//
// FFmpeg capture on macOS and Windows shares these PCM types.
package alsa

import (
	"errors"
	"time"
)

var (
	ErrClosed       = errors.New("alsa: capture closed")
	ErrBusy         = errors.New("alsa: capture busy; PipeWire or WirePlumber may own the PCM")
	ErrDisconnected = errors.New("alsa: capture device disconnected")
	ErrSettings     = errors.New("alsa: unsupported or invalid PCM settings")
	ErrSamples      = errors.New("alsa: invalid PCM frame count")
	ErrTimestamp    = errors.New("alsa: invalid monotonic capture timestamp")
)

// ServerQueueBudget leaves the other 100 ms of the 200 ms application-queue
// ceiling for the browser worklet. This excludes kernel/network/output latency.
const ServerQueueBudget = 100 * time.Millisecond

// Config describes one generation's immutable PCM format and buffer sizes.
//
// Samples are signed 16-bit, little-endian and interleaved. Reopen and recovery
// allocate new generations.
type Config struct {
	Rate, Channels             uint32
	PeriodFrames, BufferFrames uint32
	Generation                 uint64
}

// Block contains Frames valid sample frames owned by its receiver.
//
// Data survives future reads, other subscriptions and capture close.
// TimestampNS estimates the first sample's capture time in the host monotonic
// clock domain. Linux uses ALSA's timestamp/delay snapshot; macOS and Windows
// estimate from FFmpeg pipe receipt, with unmeasured FFmpeg/OS buffering.
// Hardware and driver reporting limit Linux accuracy. This is not a calendar timestamp.
type Block struct {
	Data        []byte
	Sequence    uint64
	TimestampNS int64
	Frames      uint32
	Config      Config
}

// Stats counts observed overrun and suspend recovery events.
type Stats struct{ Overruns, Suspends uint64 }
