package sysload

import "testing"

func TestParsePowerModeStrict(t *testing.T) {
	cases := []struct {
		raw    string
		want   PowerMode
		wantOK bool
	}{
		{"eco", PowerModeEco, true},
		{" Balanced ", PowerModeBalanced, true},
		{"PERFORMANCE", PowerModePerformance, true},
		{"turbo", PowerModeBalanced, false},
		{"", PowerModeBalanced, false},
	}
	for _, c := range cases {
		got, ok := ParsePowerModeStrict(c.raw)
		if got != c.want || ok != c.wantOK {
			t.Fatalf("ParsePowerModeStrict(%q) = (%s,%v), want (%s,%v)", c.raw, got, ok, c.want, c.wantOK)
		}
	}
}

func TestParsePowerModeFallsBackToBalanced(t *testing.T) {
	if got := ParsePowerMode("unknown"); got != PowerModeBalanced {
		t.Fatalf("ParsePowerMode(unknown) = %s, want balanced", got)
	}
	if got := ParsePowerMode(nil); got != PowerModeBalanced {
		t.Fatalf("ParsePowerMode(nil) = %s, want balanced", got)
	}
}

func TestPowerModeWatermark(t *testing.T) {
	if PowerModeEco.Watermark() != 0.40 {
		t.Fatalf("eco watermark = %v", PowerModeEco.Watermark())
	}
	if PowerModeBalanced.Watermark() != 0.70 {
		t.Fatalf("balanced watermark = %v", PowerModeBalanced.Watermark())
	}
	if PowerModePerformance.Watermark() != 0.85 {
		t.Fatalf("performance watermark = %v", PowerModePerformance.Watermark())
	}
}

func TestGovernorSetModeNotifiesOnce(t *testing.T) {
	g := NewGovernor(Options{})
	var got []PowerMode
	g.OnModeChange(func(m PowerMode) { got = append(got, m) })

	g.SetMode(PowerModeEco)
	g.SetMode(PowerModeEco) // 相同值不重复通知
	g.SetMode(PowerModePerformance)

	if g.Mode() != PowerModePerformance {
		t.Fatalf("mode = %s, want performance", g.Mode())
	}
	if len(got) != 2 || got[0] != PowerModeEco || got[1] != PowerModePerformance {
		t.Fatalf("listener calls = %v, want [eco performance]", got)
	}
	// 档位上限为 Normal(0.70)，性能模式水位 0.85 → 取交集 0.70
	if ceiling := g.EffectiveCeiling(); ceiling != 0.70 {
		t.Fatalf("effective ceiling = %v, want 0.70", ceiling)
	}
}

func TestGovernorWaitIfPausedReturnsImmediatelyWhenNotPaused(t *testing.T) {
	g := NewGovernor(Options{})
	if !g.WaitIfPaused(nil) {
		t.Fatal("WaitIfPaused should return true when gear is not paused")
	}
}
