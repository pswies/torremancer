package torrent

import (
	"math"
	"time"
)

// rateSmoothing is the weight of a new one-second sample in the
// exponentially smoothed rate; longer gaps weigh proportionally more.
const rateSmoothing = 0.3

// zeroSamples is the number of consecutive idle samples after which the
// smoothed rate is reported as exactly zero.
const zeroSamples = 3

// minRate is the smoothed rate, in bytes per second, below which a transfer
// counts as stalled.
const minRate = 1.0

// rateMeter turns a growing byte counter into a smoothed rate.
type rateMeter struct {
	last   int64
	lastAt time.Time
	rate   float64
	primed bool
	idle   int // consecutive samples without progress
}

// zero clears the rate, for a transfer that has nothing left to do.
func (m *rateMeter) zero() {
	m.rate, m.idle = 0, 0
}

// reset forgets the counter, for a new library session whose counters start
// from zero. The smoothed rate decays from its current value.
func (m *rateMeter) reset() {
	m.primed = false
}

// sample records the counter total at now and returns the smoothed rate.
func (m *rateMeter) sample(total int64, now time.Time) float64 {
	if !m.primed || total < m.last {
		m.last, m.lastAt, m.primed = total, now, true
		return m.rate
	}
	dt := now.Sub(m.lastAt).Seconds()
	if dt <= 0 {
		return m.rate
	}
	delta := total - m.last
	m.last, m.lastAt = total, now
	if delta == 0 {
		m.idle++
		if m.idle >= zeroSamples {
			m.rate = 0
			return 0
		}
	} else {
		m.idle = 0
	}
	alpha := 1 - math.Pow(1-rateSmoothing, dt)
	m.rate += alpha * (float64(delta)/dt - m.rate)
	if m.rate < minRate/100 {
		m.rate = 0
	}
	return m.rate
}

// eta is the time to fetch remaining bytes at rate: zero when nothing
// remains, negative when the rate is too low to estimate.
func eta(remaining int64, rate float64) time.Duration {
	if remaining <= 0 {
		return 0
	}
	if rate < minRate {
		return -1
	}
	secs := float64(remaining) / rate
	if secs > float64(math.MaxInt64/int64(time.Second)) {
		return -1
	}
	return time.Duration(secs * float64(time.Second)).Round(time.Second)
}
