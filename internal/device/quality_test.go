package device

import (
	"slices"
	"testing"
)

func TestServerArgsCarryBitRatePerTierAndQuality(t *testing.T) {
	cases := map[string]struct {
		opts SessionOptions
		want string
	}{
		"thumbnail": {TierOptions(TierThumbnail), "video_bit_rate=250000"},
		"dashboard": {SessionOptions{MaxSize: 360, MaxFPS: 5}, "video_bit_rate=250000"},
		"mobile":    {FullOptions(QualityMobile), "video_bit_rate=800000"},
		"full":      {TierOptions(TierFull), "video_bit_rate=4000000"},
		"low":       {FullOptions(QualityLow), "video_bit_rate=1500000"},
		"medium":    {FullOptions(QualityMedium), "video_bit_rate=4000000"},
		"high":      {FullOptions(QualityHigh), "video_bit_rate=8000000"},
	}
	for name, c := range cases {
		if args := buildServerArgs(1, ServerVersion, c.opts); !slices.Contains(args, c.want) {
			t.Errorf("%s: args %v lack %s", name, args, c.want)
		}
	}
}

func TestParseQualityAcceptsOnlyTheLevels(t *testing.T) {
	for in, want := range map[string]Quality{"": QualityMedium, "mobile": QualityMobile, "low": QualityLow, "medium": QualityMedium, "high": QualityHigh} {
		if got, err := ParseQuality(in); err != nil || got != want {
			t.Errorf("ParseQuality(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"ultra", "8000000", "HIGH"} {
		if _, err := ParseQuality(bad); err == nil {
			t.Errorf("ParseQuality(%q) accepted", bad)
		}
	}
}

func TestMobileRetainsFullCadenceAndAudio(t *testing.T) {
	opts := FullOptions(QualityMobile)
	if opts.MaxSize != 768 || opts.MaxFPS != 30 || !opts.wantsAudio() || qualityFor(opts.VideoBitRate) != QualityMobile {
		t.Fatalf("unexpected mobile options: %+v", opts)
	}
}

func TestLiveRateSteps(t *testing.T) {
	steps := []int{400000, 800000, 1500000, 2500000, 4000000, 6000000, 8000000}
	for i, current := range steps {
		if got := nextRate(current, QualityHigh, true); got != steps[max(0, i-1)] {
			t.Errorf("down from %d to %d", current, got)
		}
		if got := nextRate(current, QualityHigh, false); got != steps[min(len(steps)-1, i+1)] {
			t.Errorf("up from %d to %d", current, got)
		}
	}
	for _, q := range []Quality{QualityMobile, QualityLow, QualityMedium, QualityHigh} {
		if got := nextRate(q.BitRate(), q, false); got != q.BitRate() {
			t.Errorf("exceeded %s ceiling with %d", q, got)
		}
	}
}
