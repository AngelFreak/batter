package device

import "fmt"

// Quality is the full-quality view's video bitrate level. A device has one
// shared session, so the latest choice applies to everyone watching it.
type Quality string

const (
	QualityMobile Quality = "mobile"
	QualityLow    Quality = "low"
	QualityMedium Quality = "medium"
	QualityHigh   Quality = "high"
)

// Bitrates passed to scrcpy-server as video_bit_rate (its own default is
// 8 Mbps, heavy for remote viewers on relayed links).
const (
	thumbnailBitRate = 250_000
	minimumLiveRate  = 400_000
	mobileBitRate    = 800_000
	lowBitRate       = 1_500_000
	mediumBitRate    = 4_000_000
	highBitRate      = 8_000_000
)

// ParseQuality accepts the supported levels; "" means medium.
func ParseQuality(s string) (Quality, error) {
	switch q := Quality(s); q {
	case "":
		return QualityMedium, nil
	case QualityMobile, QualityLow, QualityMedium, QualityHigh:
		return q, nil
	}
	return "", fmt.Errorf("unknown quality %q (want mobile, low, medium or high)", s)
}

// BitRate is the level's video bitrate in bits per second.
func (q Quality) BitRate() int {
	switch q {
	case QualityMobile:
		return mobileBitRate
	case QualityLow:
		return lowBitRate
	case QualityHigh:
		return highBitRate
	}
	return mediumBitRate
}

// FullOptions are the full tier's session options at quality q.
func FullOptions(q Quality) SessionOptions {
	opts := TierOptions(TierFull)
	opts.VideoBitRate = q.BitRate()
	if q == QualityMobile {
		// Keep the 30 fps cadence for gestures but reduce keyframe size.
		opts.MaxSize = 768
	}
	return opts
}

// qualityFor names the level a session's bitrate corresponds to (sessions
// started without a level, e.g. via StartSession, run at scrcpy's default,
// which is High's bitrate).
func qualityFor(bitRate int) Quality {
	switch bitRate {
	case mobileBitRate:
		return QualityMobile
	case lowBitRate:
		return QualityLow
	case mediumBitRate:
		return QualityMedium
	}
	return QualityHigh
}

// nextRate steps through encoder targets without changing the saved ceiling.
func nextRate(current int, ceiling Quality, down bool) int {
	levels := [...]int{minimumLiveRate, mobileBitRate, lowBitRate, 2_500_000, mediumBitRate, 6_000_000, highBitRate}
	if current == 0 {
		current = ceiling.BitRate()
	}
	target := current
	for _, rate := range levels {
		if down && rate < current {
			target = rate
		}
		if !down && rate > current {
			target = rate
			break
		}
	}
	return min(target, ceiling.BitRate())
}
